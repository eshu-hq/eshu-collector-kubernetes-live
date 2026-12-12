// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	v4 "github.com/aws/aws-sdk-go-v2/aws/signer/v4"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// fakeClock is a settable clock so expiry and refresh are deterministic.
type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// countingPresign mints a distinct token per call and counts calls.
func countingPresign() (presignFunc, *atomic.Int64) {
	var calls atomic.Int64
	return func(context.Context) (string, error) {
		return fmt.Sprintf("https://sts.example/?n=%d", calls.Add(1)), nil
	}, &calls
}

// TestEKSTokenHasTheIAMAuthenticatorFormat proves a minted token is
// "k8s-aws-v1." plus the unpadded base64url of a SigV4 presigned
// GetCallerIdentity URL that signs the x-k8s-aws-id header and expires in 60s.
func TestEKSTokenHasTheIAMAuthenticatorFormat(t *testing.T) {
	t.Parallel()

	client := sts.New(sts.Options{
		Region:      "us-east-1",
		Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", "session"),
	})
	source := newEKSTokenSource("ops-qa", newSTSPresigner(client, "ops-qa", nil), time.Now)
	token, err := source.Token(context.Background())
	if err != nil {
		t.Fatalf("Token() error = %v", err)
	}
	if !strings.HasPrefix(token, "k8s-aws-v1.") {
		t.Fatalf("token prefix = %q, want k8s-aws-v1.", token[:min(len(token), 12)])
	}
	encoded := strings.TrimPrefix(token, "k8s-aws-v1.")
	if strings.ContainsAny(encoded, "=+/") {
		t.Fatalf("token body %q is not unpadded base64url", encoded)
	}
	raw, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("token body is not base64url: %v", err)
	}
	signed, err := url.Parse(string(raw))
	if err != nil {
		t.Fatalf("decoded token is not a URL: %v", err)
	}
	if signed.Scheme != "https" || signed.Host != "sts.us-east-1.amazonaws.com" {
		t.Fatalf("presigned host = %s://%s, want the regional STS endpoint", signed.Scheme, signed.Host)
	}
	query := signed.Query()
	for key, want := range map[string]string{
		"Action":              "GetCallerIdentity",
		"Version":             "2011-06-15",
		"X-Amz-Expires":       "60",
		"X-Amz-Algorithm":     "AWS4-HMAC-SHA256",
		"X-Amz-SignedHeaders": "host;x-k8s-aws-id",
	} {
		if got := query.Get(key); got != want {
			t.Errorf("presigned %s = %q, want %q", key, got, want)
		}
	}
	if query.Get("X-Amz-Signature") == "" || query.Get("X-Amz-Credential") == "" {
		t.Errorf("presigned URL missing signature or credential: %v", query)
	}
}

// recordingPresigner captures the request the SDK hands to the SigV4 signer,
// so the cluster-name header value (which a signature hides) is asserted.
type recordingPresigner struct {
	inner v4.HTTPPresigner
	mu    sync.Mutex
	last  *http.Request
}

func (r *recordingPresigner) PresignHTTP(
	ctx context.Context, creds aws.Credentials, req *http.Request, payloadHash, service, region string, signingTime time.Time, optFns ...func(*v4.SignerOptions),
) (string, http.Header, error) {
	r.mu.Lock()
	r.last = req.Clone(ctx)
	r.mu.Unlock()
	return r.inner.PresignHTTP(ctx, creds, req, payloadHash, service, region, signingTime, optFns...)
}

// TestEKSTokenSignsTheClusterNameHeader proves the x-k8s-aws-id header carries
// the cluster name at signing time and that two clusters sign differently.
func TestEKSTokenSignsTheClusterNameHeader(t *testing.T) {
	t.Parallel()

	client := sts.New(sts.Options{
		Region:      "us-west-2",
		Credentials: credentials.NewStaticCredentialsProvider("AKIDEXAMPLE", "secret", ""),
	})
	recorder := &recordingPresigner{inner: v4.NewSigner()}
	source := newEKSTokenSource("ops-qa", newSTSPresigner(client, "ops-qa", recorder), time.Now)
	if _, err := source.Token(context.Background()); err != nil {
		t.Fatalf("Token() error = %v", err)
	}
	if got := recorder.last.Header.Get("x-k8s-aws-id"); got != "ops-qa" {
		t.Fatalf("x-k8s-aws-id at signing = %q, want ops-qa", got)
	}
	if recorder.last.Method != http.MethodGet {
		t.Fatalf("presigned request method = %s, want GET (the authenticator replays the URL as a GET)", recorder.last.Method)
	}
	if got := recorder.last.URL.Query().Get("X-Amz-Expires"); got != "60" {
		t.Fatalf("X-Amz-Expires at signing = %q, want 60", got)
	}
}

// TestEKSTokenIsCachedUntilTheRefreshWindow proves the token is reused for 13
// minutes (15 minute EKS validity minus a 2 minute skew) and then re-minted.
func TestEKSTokenIsCachedUntilTheRefreshWindow(t *testing.T) {
	t.Parallel()

	clock := newFakeClock()
	presign, calls := countingPresign()
	source := newEKSTokenSource("ops-qa", presign, clock.Now)

	first, err := source.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	clock.Advance(12*time.Minute + 59*time.Second)
	again, err := source.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if again != first || calls.Load() != 1 {
		t.Fatalf("token re-minted inside the cache window: calls=%d", calls.Load())
	}
	clock.Advance(time.Second)
	refreshed, err := source.Token(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if refreshed == first || calls.Load() != 2 {
		t.Fatalf("token not refreshed at the 13 minute mark: calls=%d", calls.Load())
	}
}

// TestEKSTokenMintFailureIsNotCached proves a failed mint surfaces a wrapped
// error and the next call retries instead of replaying the failure.
func TestEKSTokenMintFailureIsNotCached(t *testing.T) {
	t.Parallel()

	boom := errors.New("credentials expired")
	var calls atomic.Int64
	source := newEKSTokenSource("ops-qa", func(context.Context) (string, error) {
		if calls.Add(1) == 1 {
			return "", boom
		}
		return "https://sts.example/ok", nil
	}, time.Now)

	if _, err := source.Token(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("Token() error = %v, want it to wrap the mint failure", err)
	}
	if _, err := source.Token(context.Background()); err != nil {
		t.Fatalf("Token() after a failed mint error = %v, want a retry to succeed", err)
	}
}

// stubRoundTripper records every request it receives.
type stubRoundTripper struct {
	mu       sync.Mutex
	requests []*http.Request
	status   int
}

func (s *stubRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	s.mu.Lock()
	s.requests = append(s.requests, req)
	s.mu.Unlock()
	status := s.status
	if status == 0 {
		status = http.StatusOK
	}
	return &http.Response{StatusCode: status, Body: http.NoBody, Header: http.Header{}, Request: req}, nil
}

// TestEKSTokenTransportClonesTheRequest proves the bearer header lands on a
// clone and the caller's request is never mutated.
func TestEKSTokenTransportClonesTheRequest(t *testing.T) {
	t.Parallel()

	presign, _ := countingPresign()
	source := newEKSTokenSource("ops-qa", presign, time.Now)
	base := &stubRoundTripper{}
	transport := source.wrapTransport(base)

	req, err := http.NewRequest(http.MethodGet, "https://cluster.example/api/v1/namespaces", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := transport.RoundTrip(req)
	if err != nil {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	_ = resp.Body.Close()
	if req.Header.Get("Authorization") != "" {
		t.Fatal("RoundTrip mutated the caller's request")
	}
	if len(base.requests) != 1 {
		t.Fatalf("base saw %d requests, want 1", len(base.requests))
	}
	got := base.requests[0].Header.Get("Authorization")
	if !strings.HasPrefix(got, "Bearer k8s-aws-v1.") {
		t.Fatalf("Authorization = %q, want a k8s-aws-v1 bearer token", got)
	}
}

type closeTrackingBody struct{ closed atomic.Bool }

func (b *closeTrackingBody) Read([]byte) (int, error) { return 0, io.EOF }
func (b *closeTrackingBody) Close() error             { b.closed.Store(true); return nil }

// TestEKSTokenTransportFailureClosesTheBody proves a mint failure still honors
// the RoundTripper contract: the request body is closed and the error wraps
// the cause.
func TestEKSTokenTransportFailureClosesTheBody(t *testing.T) {
	t.Parallel()

	boom := errors.New("sts unreachable")
	source := newEKSTokenSource("ops-qa", func(context.Context) (string, error) { return "", boom }, time.Now)
	body := &closeTrackingBody{}
	req, err := http.NewRequest(http.MethodPost, "https://cluster.example/x", body)
	if err != nil {
		t.Fatal(err)
	}
	base := &stubRoundTripper{}
	if _, err := source.wrapTransport(base).RoundTrip(req); !errors.Is(err, boom) {
		t.Fatalf("RoundTrip() error = %v, want it to wrap the mint failure", err)
	}
	if !body.closed.Load() {
		t.Error("request body not closed on a mint failure")
	}
	if len(base.requests) != 0 {
		t.Error("request reached the cluster without a token")
	}
}

// TestEKSTokenTransportRefreshesAfterUnauthorized proves a 401 drops the
// cached token, so one rejected token cannot stick for the rest of its window.
func TestEKSTokenTransportRefreshesAfterUnauthorized(t *testing.T) {
	t.Parallel()

	presign, calls := countingPresign()
	source := newEKSTokenSource("ops-qa", presign, time.Now)
	base := &stubRoundTripper{status: http.StatusUnauthorized}
	transport := source.wrapTransport(base)
	for range 2 {
		req, _ := http.NewRequest(http.MethodGet, "https://cluster.example/api", nil)
		resp, err := transport.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	if calls.Load() != 2 {
		t.Fatalf("mints = %d, want a fresh token after a 401", calls.Load())
	}
}

// TestEKSTokenTransportIsRaceFreeAndMintsOnce hammers one transport from many
// goroutines under -race: every request carries a token and the shared source
// mints exactly once.
func TestEKSTokenTransportIsRaceFreeAndMintsOnce(t *testing.T) {
	t.Parallel()

	presign, calls := countingPresign()
	source := newEKSTokenSource("ops-qa", presign, time.Now)
	base := &stubRoundTripper{}
	transport := source.wrapTransport(base)

	const workers = 64
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodGet, "https://cluster.example/api", nil)
			resp, err := transport.RoundTrip(req)
			if err != nil {
				errs <- err
				return
			}
			_ = resp.Body.Close()
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("RoundTrip() error = %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("mints = %d across %d concurrent requests, want 1", calls.Load(), workers)
	}
	for _, req := range base.requests {
		if !strings.HasPrefix(req.Header.Get("Authorization"), "Bearer k8s-aws-v1.") {
			t.Fatalf("a concurrent request left without a bearer token: %q", req.Header.Get("Authorization"))
		}
	}
}
