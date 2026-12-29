// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-kubernetes-live"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	eshuotel "github.com/eshu-hq/eshu-sdk/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const (
	testW3CTraceID     = "4bf92f3577b34da6a3ce929d0e0e4736"
	testW3CParentSpan  = "00f067aa0ba902b7"
	testW3CTraceparent = "00-" + testW3CTraceID + "-" + testW3CParentSpan + "-01"
)

func eksFailureRequest(t *testing.T, tc *sdk.TraceContext, externalID string) string {
	t.Helper()
	raw, err := json.Marshal(collector.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           liveClaim(t),
		Contract:        collector.Contract(),
		TraceContext:    tc,
		Config: map[string]any{
			"cluster_id": "ops-qa-1",
			"provider":   "eks",
			"source_uri": "https://kubernetes.default.svc",
			"aws": map[string]any{
				"region": "us-east-1",
				"assume_role": map[string]any{
					"mode":        "central_assume_role",
					"role_arn":    "arn:aws:iam::111122223333:role/eshu-test-role",
					"external_id": externalID,
				},
			},
			"eks": map[string]any{
				"cluster_name": "ops-qa",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// TestRunClaimW3CTraceparentJoinsSnapshotAndEKSAuthSpans proves both
// request.trace_context and TRACEPARENT/TRACESTATE env fallback propagate into
// live kubernetes_live.snapshot and kubernetes_live.eks.auth spans (verified
// post-shutdown via tracetest.SpanRecorder), populate Result.Telemetry with
// explicit histogram bounds, keep stdout pure JSON, and emit canonical JSON
// logs on stderr without leaking credentials.
func TestRunClaimW3CTraceparentJoinsSnapshotAndEKSAuthSpans(t *testing.T) {
	emptyFile := filepath.Join(t.TempDir(), "empty-aws-file")
	if err := os.WriteFile(emptyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", emptyFile)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", emptyFile)
	t.Setenv("AWS_PROFILE", "nonexistent-eshu-test-profile")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	const testExtID = "eshu-secret-trace-external-id"

	cases := []struct {
		name        string
		reqTC       *sdk.TraceContext
		envParent   string
		envState    string
		wantTraceID string
	}{
		{
			name:        "request trace_context",
			reqTC:       &sdk.TraceContext{Traceparent: testW3CTraceparent, Tracestate: "eshu=req"},
			wantTraceID: testW3CTraceID,
		},
		{
			name:        "env TRACEPARENT fallback",
			envParent:   testW3CTraceparent,
			envState:    "eshu=env",
			wantTraceID: testW3CTraceID,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TRACEPARENT", tc.envParent)
			t.Setenv("TRACESTATE", tc.envState)

			recorder := tracetest.NewSpanRecorder()
			var stdout, stderr bytes.Buffer
			err := runClaimWithOptions(
				context.Background(),
				[]string{"--sdk-stdio"},
				strings.NewReader(eksFailureRequest(t, tc.reqTC, testExtID)),
				&stdout,
				&stderr,
				getenv,
				time.Now,
				func(cfg *eshuotel.CollectorConfig) {
					cfg.DisableGlobalProviders = true
				},
				func(rt *eshuotel.CollectorRuntime) {
					rt.TracerProvider.RegisterSpanProcessor(recorder)
				},
			)
			if err != nil {
				t.Fatalf("runClaimWithOptions() error = %v", err)
			}

			// stdout must be strictly one pure JSON sdk.Result document.
			if strings.Count(stdout.String(), "\n") != 1 {
				t.Fatalf("stdout = %q, want single JSON line", stdout.String())
			}
			var result sdk.Result
			dec := json.NewDecoder(&stdout)
			dec.DisallowUnknownFields()
			if err := dec.Decode(&result); err != nil {
				t.Fatalf("stdout is not pure sdk.Result JSON: %v", err)
			}
			if result.Telemetry == nil {
				t.Fatal("Result.Telemetry = nil, want live telemetry delta")
			}
			if err := result.Telemetry.Validate(); err != nil {
				t.Fatalf("Result.Telemetry.Validate() error = %v", err)
			}
			var sawHist bool
			for _, h := range result.Telemetry.Histograms {
				if h.Name == collector.MetricSnapshotDurationSeconds {
					sawHist = true
					if !slices.Equal(h.Bounds, collector.SnapshotDurationBuckets()) {
						t.Fatalf("histogram bounds = %v, want %v", h.Bounds, collector.SnapshotDurationBuckets())
					}
				}
			}
			if !sawHist {
				t.Fatalf("missing %s histogram in Result.Telemetry", collector.MetricSnapshotDurationSeconds)
			}

			// Verify spans post-shutdown via tracetest.SpanRecorder.
			var sawSnapshot, sawEKSAuth bool
			for _, sp := range recorder.Ended() {
				if got := sp.SpanContext().TraceID().String(); got != tc.wantTraceID {
					t.Errorf("span %q trace_id = %q, want %q", sp.Name(), got, tc.wantTraceID)
				}
				switch sp.Name() {
				case "kubernetes_live.snapshot":
					sawSnapshot = true
					if sp.Status().Code != codes.Error {
						t.Errorf("kubernetes_live.snapshot status = %v, want codes.Error", sp.Status().Code)
					}
				case "kubernetes_live.eks.auth":
					sawEKSAuth = true
					if sp.Status().Code != codes.Error {
						t.Errorf("kubernetes_live.eks.auth status = %v, want codes.Error", sp.Status().Code)
					}
				}
			}
			if !sawSnapshot || !sawEKSAuth {
				t.Fatalf("ended spans missing required spans: snapshot=%v eks_auth=%v", sawSnapshot, sawEKSAuth)
			}

			// stderr must carry canonical JSON logs with trace_id and zero secret leaks.
			if strings.Contains(stderr.String(), testExtID) || strings.Contains(stdout.String(), testExtID) {
				t.Fatalf("external_id leaked into output")
			}
			var sawTracedLog bool
			for _, line := range strings.Split(strings.TrimSpace(stderr.String()), "\n") {
				var rec map[string]any
				if err := json.Unmarshal([]byte(line), &rec); err != nil {
					t.Fatalf("stderr line %q is not valid JSON: %v", line, err)
				}
				if rec["message"] == "kubernetes live eks auth failed" && rec["trace_id"] == tc.wantTraceID {
					sawTracedLog = true
				}
			}
			if !sawTracedLog {
				t.Fatalf("stderr missing canonical EKS auth log with trace_id %q:\n%s", tc.wantTraceID, stderr.String())
			}
		})
	}
}

// TestRunClaimRejectsInvalidOTLPWithoutEchoingCredentials proves an invalid
// OTLP endpoint fails closed without echoing raw URLs or credentials to stderr.
func TestRunClaimRejectsInvalidOTLPWithoutEchoingCredentials(t *testing.T) {
	const secret = "SECRET-OTLP-CREDS-4421"
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "ftp://user:"+secret+"@bad-otlp.example:4317")

	var stdout, stderr bytes.Buffer
	err := runClaim(context.Background(), nil, strings.NewReader(opsQaRequest(t)), &stdout, &stderr, noBackendGetenv, time.Now)
	if err == nil {
		t.Fatal("runClaim(invalid OTLP endpoint) error = nil, want failure")
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), "bad-otlp.example") {
		t.Fatalf("error echoed raw OTLP endpoint/credentials: %v", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on bootstrap failure", stdout.String())
	}
}

// TestRunClaimCanceledStillFlushesSpans proves a canceled host claim still
// flushes spans post-shutdown using context.WithoutCancel(ctx).
func TestRunClaimCanceledStillFlushesSpans(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	recorder := tracetest.NewSpanRecorder()
	var stdout, stderr bytes.Buffer
	err := runClaimWithOptions(
		ctx,
		nil,
		strings.NewReader(opsQaRequest(t)),
		&stdout,
		&stderr,
		noBackendGetenv,
		time.Now,
		func(cfg *eshuotel.CollectorConfig) {
			cfg.DisableGlobalProviders = true
		},
		func(rt *eshuotel.CollectorRuntime) {
			rt.TracerProvider.RegisterSpanProcessor(recorder)
		},
	)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("runClaimWithOptions(canceled) error = %v, want context.Canceled", err)
	}
	if stdout.Len() != 0 {
		t.Fatalf("stdout = %q, want empty on host cancel", stdout.String())
	}
	var sawSnapshot bool
	for _, sp := range recorder.Ended() {
		if sp.Name() == "kubernetes_live.snapshot" && sp.Status().Code == codes.Error {
			sawSnapshot = true
		}
	}
	if !sawSnapshot {
		t.Fatalf("expected kubernetes_live.snapshot span flushed post-shutdown with codes.Error, got %d spans", len(recorder.Ended()))
	}
}
