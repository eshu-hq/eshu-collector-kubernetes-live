// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// eksSessionName names every cross-account session the collector opens. A
// fixed name keeps CloudTrail attribution stable across claims; it is the same
// name the AWS cloud collector uses, so one role serves both.
const eksSessionName = "eshu-collector-scope-read"

// eksRolePattern admits only IAM role ARNs. The config decoder enforces the
// same pattern; this copy guards targets built without it.
var eksRolePattern = regexp.MustCompile(`^arn:(aws|aws-us-gov):iam::([0-9]{12}):role/(.+)$`)

// EKSAuthStage names the step of EKS credential resolution that failed, so an
// operator can tell a denied AssumeRole from a wrong account or a bad cluster
// without reading SDK internals.
type EKSAuthStage string

const (
	// EKSStageConfig is an EKS target that is missing its aws or eks block.
	EKSStageConfig EKSAuthStage = "config"
	// EKSStageLoadConfig is loading the ambient AWS configuration.
	EKSStageLoadConfig EKSAuthStage = "load_config"
	// EKSStageAssumeRole is the central cross-account sts:AssumeRole call.
	EKSStageAssumeRole EKSAuthStage = "assume_role"
	// EKSStageVerifyIdentity is the sts:GetCallerIdentity account check.
	EKSStageVerifyIdentity EKSAuthStage = "verify_identity"
	// EKSStageDescribeCluster is the eks:DescribeCluster call.
	EKSStageDescribeCluster EKSAuthStage = "describe_cluster"
	// EKSStageValidateCluster is validation of the DescribeCluster answer.
	EKSStageValidateCluster EKSAuthStage = "validate_cluster"
)

// ErrEKSAccountMismatch reports an assumed session whose account is not the
// role's account.
var ErrEKSAccountMismatch = errors.New("assumed session account does not match the role account")

// EKSAuthError is a failed EKS credential resolution. It carries the failed
// stage and wraps the cause (%w), so retry and dead-letter classification
// downstream still sees the SDK error. It never carries credentials, tokens,
// or the external ID.
type EKSAuthError struct {
	Stage   EKSAuthStage
	Cluster string
	Err     error
}

// Error implements error.
func (e *EKSAuthError) Error() string {
	return fmt.Sprintf("eks auth %s failed for cluster %q: %v", e.Stage, e.Cluster, e.Err)
}

// Unwrap exposes the cause to errors.Is and errors.As.
func (e *EKSAuthError) Unwrap() error { return e.Err }

// eksDeps are the seams EKS resolution reaches AWS through. Production uses
// the real SDK; tests point the same SDK clients at a stub endpoint.
type eksDeps struct {
	loadConfig func(ctx context.Context, region string) (aws.Config, error)
	newSTS     func(aws.Config) *sts.Client
	newEKS     func(aws.Config) *eks.Client
	now        func() time.Time
	tracer     trace.Tracer
}

// defaultEKSDeps loads the ambient AWS credential chain (IRSA web identity in
// a pod) for the target region and builds real SDK clients.
func defaultEKSDeps() eksDeps {
	return eksDeps{
		loadConfig: func(ctx context.Context, region string) (aws.Config, error) {
			return awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
		},
		newSTS: func(cfg aws.Config) *sts.Client { return sts.NewFromConfig(cfg) },
		newEKS: func(cfg aws.Config) *eks.Client { return eks.NewFromConfig(cfg) },
		now:    time.Now,
	}
}

// eksConnection is a resolved EKS cluster: the API server address, its CA, and
// the token source that signs requests. It holds no static credential; the
// token source mints short-lived presigned tokens from the (assumed) session.
type eksConnection struct {
	host   string
	caData []byte
	tokens *eksTokenSource
}

// resolveEKS runs the cross-account credential path for one EKS target:
// ambient credentials -> optional central AssumeRole (eager, verified against
// the role's account) -> eks:DescribeCluster -> validated endpoint and CA. It
// never falls back to in-cluster or kubeconfig credentials: any failure is a
// typed *EKSAuthError. Each call builds its own AWS config, credentials cache,
// and token source, so one target's failure cannot affect another.
func resolveEKS(ctx context.Context, deps eksDeps, target kuberneteslive.ClusterTarget) (conn *eksConnection, err error) {
	tracer := deps.tracer
	if tracer == nil {
		tracer = otel.Tracer(TracerName)
	}
	ctx, span := tracer.Start(ctx, "kubernetes_live.eks.auth")
	defer func() {
		if err != nil {
			errClass := eksAuthErrorClass(err)
			attrs := []attribute.KeyValue{attribute.String("error.class", errClass)}
			var authErr *EKSAuthError
			if errors.As(err, &authErr) {
				attrs = append(attrs, attribute.String("eks.auth.stage", allowEKSAuthStage(authErr.Stage)))
			}
			span.SetAttributes(attrs...)
			span.SetStatus(codes.Error, errClass)
		}
		span.End()
	}()

	if target.EKS == nil || target.AWS == nil {
		return nil, &EKSAuthError{Stage: EKSStageConfig, Cluster: target.ClusterID, Err: errors.New("eks target requires aws and eks blocks")}
	}
	clusterName := target.EKS.ClusterName
	region := target.AWS.Region
	fail := func(stage EKSAuthStage, cause error) error {
		return &EKSAuthError{Stage: stage, Cluster: clusterName, Err: cause}
	}
	span.SetAttributes(
		attribute.Bool("eks.auth.assume_role", target.AWS.AssumeRole != nil),
	)

	cfg, err := deps.loadConfig(ctx, region)
	if err != nil {
		return nil, fail(EKSStageLoadConfig, err)
	}
	cfg.Region = region
	if role := target.AWS.AssumeRole; role != nil {
		assumed, stage, err := assumeEKSRole(ctx, deps, cfg, role)
		if err != nil {
			return nil, fail(stage, err)
		}
		cfg = assumed
	}

	describe, err := deps.newEKS(cfg).DescribeCluster(ctx, &eks.DescribeClusterInput{Name: aws.String(clusterName)})
	if err != nil {
		return nil, fail(EKSStageDescribeCluster, err)
	}
	host, caData, err := validateEKSCluster(describe, clusterName)
	if err != nil {
		return nil, fail(EKSStageValidateCluster, err)
	}
	presign := newSTSPresigner(deps.newSTS(cfg), clusterName, nil)
	return &eksConnection{host: host, caData: caData, tokens: newEKSTokenSource(clusterName, presign, deps.now)}, nil
}

// assumeEKSRole exchanges the ambient credentials for the central role. The
// exchange is eager, so a denial fails here with the role named instead of
// surfacing later as a generic error. The assumed account is then checked
// against the account in the role ARN, and a mismatch fails at the
// verify_identity stage with the assumed role named. The returned config issues
// every call with the cached assumed credentials; ambient credentials do not
// leave this function.
func assumeEKSRole(ctx context.Context, deps eksDeps, base aws.Config, role *kuberneteslive.AWSAssumeRole) (aws.Config, EKSAuthStage, error) {
	match := eksRolePattern.FindStringSubmatch(role.RoleARN)
	if match == nil || strings.TrimSpace(match[3]) == "" {
		return aws.Config{}, EKSStageAssumeRole, errors.New("assume role ARN is not an IAM role ARN")
	}
	if strings.TrimSpace(role.ExternalID) == "" {
		return aws.Config{}, EKSStageAssumeRole, errors.New("assume role external ID is required")
	}
	provider := stscreds.NewAssumeRoleProvider(deps.newSTS(base), role.RoleARN, func(o *stscreds.AssumeRoleOptions) {
		o.ExternalID = aws.String(role.ExternalID)
		o.RoleSessionName = eksSessionName
	})
	cache := aws.NewCredentialsCache(provider)
	if _, err := cache.Retrieve(ctx); err != nil {
		return aws.Config{}, EKSStageAssumeRole, fmt.Errorf("assume role %s: %w", role.RoleARN, err)
	}
	assumed := base
	assumed.Credentials = cache

	identity, err := deps.newSTS(assumed).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return aws.Config{}, EKSStageVerifyIdentity, fmt.Errorf("verify caller identity after assuming %s: %w", role.RoleARN, err)
	}
	if got := aws.ToString(identity.Account); got != match[2] {
		return aws.Config{}, EKSStageVerifyIdentity, fmt.Errorf("%w: got %q, want %q after assuming %s", ErrEKSAccountMismatch, got, match[2], role.RoleARN)
	}
	return assumed, "", nil
}

// validateEKSCluster checks the DescribeCluster answer before it becomes a
// REST config: the cluster name must be the one asked for, the endpoint must
// be an https URL, and the CA must be base64 PEM that yields a certificate.
func validateEKSCluster(out *eks.DescribeClusterOutput, wantName string) (string, []byte, error) {
	if out == nil || out.Cluster == nil {
		return "", nil, errors.New("describe cluster returned no cluster")
	}
	cluster := out.Cluster
	if got := aws.ToString(cluster.Name); got != wantName {
		return "", nil, fmt.Errorf("describe cluster returned cluster %q, want %q", got, wantName)
	}
	endpoint := strings.TrimSpace(aws.ToString(cluster.Endpoint))
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return "", nil, errors.New("cluster endpoint is not an https URL")
	}
	if cluster.CertificateAuthority == nil || strings.TrimSpace(aws.ToString(cluster.CertificateAuthority.Data)) == "" {
		return "", nil, errors.New("cluster certificate authority data is missing")
	}
	ca, err := base64.StdEncoding.DecodeString(aws.ToString(cluster.CertificateAuthority.Data))
	if err != nil {
		return "", nil, errors.New("cluster certificate authority data is not base64")
	}
	if !x509.NewCertPool().AppendCertsFromPEM(ca) {
		return "", nil, errors.New("cluster certificate authority data holds no PEM certificate")
	}
	return endpoint, ca, nil
}

// TracerName scopes the OpenTelemetry spans this adapter emits.
const TracerName = "github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive/clientgo"

func allowEKSAuthStage(stage EKSAuthStage) string {
	switch stage {
	case EKSStageConfig,
		EKSStageLoadConfig,
		EKSStageAssumeRole,
		EKSStageVerifyIdentity,
		EKSStageDescribeCluster,
		EKSStageValidateCluster:
		return string(stage)
	default:
		return "other"
	}
}

func eksAuthErrorClass(err error) string {
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	}
	var authErr *EKSAuthError
	if errors.As(err, &authErr) {
		return "eks_auth_" + allowEKSAuthStage(authErr.Stage)
	}
	return "eks_auth_failed"
}
