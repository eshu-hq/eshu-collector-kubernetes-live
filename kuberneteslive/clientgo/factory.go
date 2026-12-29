// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"go.opentelemetry.io/otel/trace"
	"k8s.io/client-go/rest"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// kubeconfigEnv is the only operator knob the factory reads. It names one
// kubeconfig file for out-of-cluster collection (local runs, rehearsals).
// The in-cluster ServiceAccount needs no knob: the pod runs with
// serviceAccountName eshu-kubernetes-live-collector and KUBECONFIG unset.
const kubeconfigEnv = "KUBECONFIG"

// FactoryOption tunes DefaultFactory.
type FactoryOption func(*factoryConfig)

type factoryConfig struct {
	logger *slog.Logger
	tracer trace.Tracer
	eks    eksDeps
}

// WithLogger sets the logger that records EKS credential-resolution failures.
// The default is slog.Default(). Log records carry the cluster, region, stage,
// and error, never a token, credential, or external ID.
func WithLogger(logger *slog.Logger) FactoryOption {
	return func(c *factoryConfig) {
		if logger != nil {
			c.logger = logger
		}
	}
}

// WithTracer sets the OpenTelemetry tracer used for EKS credential-resolution
// spans (kubernetes_live.eks.auth). When unset, resolveEKS uses the global
// OpenTelemetry tracer provider.
func WithTracer(tracer trace.Tracer) FactoryOption {
	return func(c *factoryConfig) {
		if tracer != nil {
			c.tracer = tracer
		}
	}
}

// withEKSDeps swaps the AWS seams; tests point them at a stub endpoint.
func withEKSDeps(deps eksDeps) FactoryOption {
	return func(c *factoryConfig) { c.eks = deps }
}

// DefaultFactory builds the ClientFactory the binary wires into the Handler.
// A target with an eks or aws block reaches its Amazon EKS cluster through
// ambient AWS credentials, an optional central cross-account role, and
// presigned STS bearer tokens, and never falls back to another credential
// source (a target carrying only one of the two blocks fails closed at the
// config stage). Any other target resolves from the process environment: an
// explicit KUBECONFIG first, then the in-cluster service account, and a bounded
// error when neither exists. The target carries only the durable cluster
// identity and AWS identifiers, never credentials; failed EKS auth records a
// structured failure log carrying cluster, region, stage, and error, while
// tokens, credentials, and external IDs never reach a fact, a log, or a status.
func DefaultFactory(getenv func(string) string, opts ...FactoryOption) kuberneteslive.ClientFactory {
	if getenv == nil {
		getenv = os.Getenv
	}
	cfg := factoryConfig{logger: slog.Default(), eks: defaultEKSDeps()}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.tracer != nil {
		cfg.eks.tracer = cfg.tracer
	}
	return kuberneteslive.ClientFactoryFunc(func(ctx context.Context, target kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
		auth, err := resolveAuth(ctx, getenv, target, cfg.eks)
		if err != nil {
			logEKSFailure(ctx, cfg.logger, target, err)
			return nil, err
		}
		clientset, dynamicClient, err := NewClients(auth)
		if err != nil {
			return nil, fmt.Errorf("build kubernetes client for cluster %q: %w", target.ClusterID, err)
		}
		// No ping here: the source issues the single recorded PingReadOnly
		// right after the factory returns, so readiness stays one API call.
		return NewAdapter(clientset, WithDynamicClient(dynamicClient),
			WithDisabledPlatformFamilies(target.DisabledPlatformFamilies...),
			WithCrossplaneManagedResources(target.CrossplaneManagedResources...)), nil
	})
}

// logEKSFailure records one failed EKS credential resolution with its stage so
// an operator can tell a denied AssumeRole from a wrong account or a bad
// cluster. The handler reports only a failure class, so this is the line that
// names the cause. Non-EKS failures are already bounded errors and are not
// logged here.
func logEKSFailure(ctx context.Context, logger *slog.Logger, target kuberneteslive.ClusterTarget, err error) {
	var authErr *EKSAuthError
	if !errors.As(err, &authErr) {
		return
	}
	// ClusterTarget is exported, so a hand-built target may lack its aws or
	// eks block; that case is the config-stage error being logged here.
	region := ""
	if target.AWS != nil {
		region = target.AWS.Region
	}
	logger.ErrorContext(ctx, "kubernetes live eks auth failed",
		slog.String("phase", "discovery"),
		slog.String("cluster_id", target.ClusterID),
		slog.String("aws_region", region),
		slog.String("eks_auth_stage", string(authErr.Stage)),
		slog.String("error", authErr.Error()),
	)
}

// resolveAuth picks the auth mode for one target. A target with an eks or aws
// block resolves through AWS (assume role, describe cluster, presigned tokens)
// and fails closed rather than falling back to the environment: a missing role
// or half-configured target must never silently read a different cluster. Every
// other target resolves from the process environment: an explicit KUBECONFIG
// wins over ambient in-cluster files so tests and rehearsals can pin the
// backend without touching the pod path; with KUBECONFIG unset the in-cluster
// service account is tried, and with neither present the factory fails closed
// with a retryable error instead of an anonymous client.
func resolveAuth(ctx context.Context, getenv func(string) string, target kuberneteslive.ClusterTarget, eks eksDeps) (AuthConfig, error) {
	if target.EKS != nil || target.AWS != nil {
		conn, err := resolveEKS(ctx, eks, target)
		if err != nil {
			return AuthConfig{}, err
		}
		return AuthConfig{Mode: AuthModeEKS, eks: conn}, nil
	}
	if path := strings.TrimSpace(getenv(kubeconfigEnv)); path != "" {
		return AuthConfig{Mode: AuthModeKubeconfig, KubeconfigPath: path}, nil
	}
	if _, err := rest.InClusterConfig(); err == nil {
		return AuthConfig{Mode: AuthModeInCluster}, nil
	}
	return AuthConfig{}, fmt.Errorf("no kubernetes backend configured: set %s or run under the in-cluster service account", kubeconfigEnv)
}
