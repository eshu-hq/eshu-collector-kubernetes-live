// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go/middleware"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

const (
	// eksV1Prefix is the version prefix of an EKS bearer token. The token
	// body is the unpadded base64url of a presigned STS GetCallerIdentity URL,
	// the same wire format as `aws eks get-token` and aws-iam-authenticator.
	eksV1Prefix = "k8s-aws-v1."
	// eksClusterIDHeader carries the EKS cluster name into the signature so a
	// token minted for one cluster cannot authenticate to another.
	eksClusterIDHeader = "x-k8s-aws-id"
	// eksPresignExpires is the X-Amz-Expires value (seconds) the EKS
	// authenticator requires on the presigned URL.
	eksPresignExpires = "60"
	// eksTokenLifetime is how long the EKS authenticator accepts a token after
	// it is minted.
	eksTokenLifetime = 15 * time.Minute
	// eksTokenRefreshSkew refreshes a token this long before it stops being
	// valid, so a request never races the expiry. Tokens are therefore reused
	// for 13 minutes.
	eksTokenRefreshSkew = 2 * time.Minute
)

// presignFunc returns one freshly presigned STS GetCallerIdentity URL for the
// target cluster. It never logs or returns credential material beyond the URL.
type presignFunc func(ctx context.Context) (string, error)

// eksTokenSource mints and caches the bearer token for one EKS cluster. One
// source serves every client built from the same rest.Config (the typed and
// dynamic clients), so a refresh is a single mint. The mutex serializes
// minting on purpose: concurrent requests at expiry wait for one mint rather
// than each calling STS. The mint runs under the first caller's context and
// credentials refresh through the SDK credentials cache, which never calls
// back into this source, so the lock order is acyclic; a waiter blocks for at
// most one bounded mint. A source belongs to exactly one target, so one
// cluster failing to mint never touches another cluster's token.
type eksTokenSource struct {
	clusterName string
	presign     presignFunc
	now         func() time.Time

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

// newEKSTokenSource builds the token source for one cluster. A nil clock uses
// time.Now.
func newEKSTokenSource(clusterName string, presign presignFunc, now func() time.Time) *eksTokenSource {
	if now == nil {
		now = time.Now
	}
	return &eksTokenSource{clusterName: clusterName, presign: presign, now: now}
}

// Token returns the cached token, minting a new one when none is cached or the
// cached one is inside the refresh window. A failed mint is never cached.
func (s *eksTokenSource) Token(ctx context.Context) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token != "" && s.now().Before(s.expiresAt.Add(-eksTokenRefreshSkew)) {
		return s.token, nil
	}
	mintedAt := s.now()
	signed, err := s.presign(ctx)
	if err != nil {
		return "", fmt.Errorf("mint EKS bearer token for cluster %q: %w", s.clusterName, err)
	}
	s.token = eksV1Prefix + base64.RawURLEncoding.EncodeToString([]byte(signed))
	s.expiresAt = mintedAt.Add(eksTokenLifetime)
	return s.token, nil
}

// invalidate drops the cached token when it still equals rejected, so a token
// the API server refused is not reused while a newer one is kept.
func (s *eksTokenSource) invalidate(rejected string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.token == rejected {
		s.token = ""
		s.expiresAt = time.Time{}
	}
}

// wrapTransport is the rest.Config.WrapTransport hook: it installs the bearer
// token on every request the clients issue.
func (s *eksTokenSource) wrapTransport(base http.RoundTripper) http.RoundTripper {
	if base == nil {
		base = http.DefaultTransport
	}
	return &eksTokenTransport{base: base, tokens: s}
}

// eksTokenTransport attaches a fresh-enough EKS bearer token to each request.
type eksTokenTransport struct {
	base   http.RoundTripper
	tokens *eksTokenSource
}

// RoundTrip clones the request before setting the Authorization header, so the
// caller's request is never mutated, as the http.RoundTripper contract
// requires. A mint failure closes the body and returns a wrapped error; the
// request never reaches the cluster without a token.
func (t *eksTokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	token, err := t.tokens.Token(req.Context())
	if err != nil {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, err
	}
	clone := req.Clone(req.Context())
	clone.Header.Set("Authorization", "Bearer "+token)
	resp, err := t.base.RoundTrip(clone)
	if err == nil && resp.StatusCode == http.StatusUnauthorized {
		t.tokens.invalidate(token)
	}
	return resp, err
}

// WrappedRoundTripper lets client-go inspect the transport chain.
func (t *eksTokenTransport) WrappedRoundTripper() http.RoundTripper { return t.base }

// newSTSPresigner returns the presignFunc that signs an STS GetCallerIdentity
// URL for clusterName with the client's credentials and region. A nil
// presigner uses the SDK's SigV4 signer; tests pass a recording one.
func newSTSPresigner(client *sts.Client, clusterName string, presigner sts.HTTPPresignerV4) presignFunc {
	presignClient := sts.NewPresignClient(client)
	return func(ctx context.Context) (string, error) {
		request, err := presignClient.PresignGetCallerIdentity(ctx, &sts.GetCallerIdentityInput{}, func(o *sts.PresignOptions) {
			if presigner != nil {
				o.Presigner = presigner
			}
			o.ClientOptions = append(o.ClientOptions, func(opts *sts.Options) {
				opts.APIOptions = append(opts.APIOptions, addEKSTokenParams(clusterName))
			})
		})
		if err != nil {
			return "", fmt.Errorf("presign sts GetCallerIdentity: %w", err)
		}
		return request.URL, nil
	}
}

// addEKSTokenParams adds the cluster-name header and the 60 second expiry to
// the request before the SDK signs it, so both are covered by the signature.
func addEKSTokenParams(clusterName string) func(*middleware.Stack) error {
	return func(stack *middleware.Stack) error {
		return stack.Build.Add(middleware.BuildMiddlewareFunc("eksTokenParams", func(
			ctx context.Context, in middleware.BuildInput, next middleware.BuildHandler,
		) (middleware.BuildOutput, middleware.Metadata, error) {
			req, ok := in.Request.(*smithyhttp.Request)
			if !ok {
				return middleware.BuildOutput{}, middleware.Metadata{}, fmt.Errorf("unexpected sts request type %T", in.Request)
			}
			req.Header.Set(eksClusterIDHeader, clusterName)
			query := req.URL.Query()
			query.Set("X-Amz-Expires", eksPresignExpires)
			req.URL.RawQuery = query.Encode()
			return next.HandleBuild(ctx, in)
		}), middleware.After)
	}
}
