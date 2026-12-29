// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// TestEKSAuthSpanSuccessAndErrorViaSpanRecorder proves WithTracer makes
// kubernetes_live.eks.auth spans live on both success and failure, joining the
// parent span context, recording codes.Error with bounded error.class and
// eks.auth.stage on failures, and never emitting raw error events, cluster
// IDs, cluster names, AWS regions, role ARNs, or external IDs on spans.
func TestEKSAuthSpanSuccessAndErrorViaSpanRecorder(t *testing.T) {
	t.Parallel()

	traceID, err := trace.TraceIDFromHex("4bf92f3577b34da6a3ce929d0e0e4736")
	if err != nil {
		t.Fatal(err)
	}
	spanID, err := trace.SpanIDFromHex("00f067aa0ba902b7")
	if err != nil {
		t.Fatal(err)
	}
	parentCtx := trace.ContextWithRemoteSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    traceID,
		SpanID:     spanID,
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	}))

	assertNoUnboundedSpanData := func(t *testing.T, sp sdktrace.ReadOnlySpan) {
		t.Helper()
		if len(sp.Events()) != 0 {
			t.Fatalf("span %q recorded %d events (RecordError must not be used)", sp.Name(), len(sp.Events()))
		}
		for _, secret := range []string{testExternalID, testRoleARN, "ops-qa-1", "ops-qa", "us-east-1"} {
			if strings.Contains(sp.Status().Description, secret) {
				t.Fatalf("span status description %q leaked %q", sp.Status().Description, secret)
			}
		}
		for _, attr := range sp.Attributes() {
			k, v := string(attr.Key), attr.Value.AsString()
			if k == "cluster_id" || k == "aws.region" {
				t.Fatalf("span unexpectedly set unbounded attribute %q=%q", k, v)
			}
			for _, secret := range []string{testExternalID, testRoleARN, "ops-qa-1", "ops-qa", "us-east-1"} {
				if strings.Contains(v, secret) {
					t.Fatalf("span attribute %q=%q leaked %q", k, v, secret)
				}
			}
		}
	}

	t.Run("success", func(t *testing.T) {
		t.Parallel()

		recorder := tracetest.NewSpanRecorder()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

		stub := newAWSK8sStub(t, &stubCluster{name: "ops-qa", namespaces: []string{"default"}})
		factory := DefaultFactory(
			func(string) string { return "" },
			withEKSDeps(stub.deps()),
			WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
			WithTracer(tp.Tracer(TracerName)),
		)
		if _, err := factory.Client(parentCtx, eksTarget("ops-qa-1", "ops-qa", testRoleARN)); err != nil {
			t.Fatalf("Client() error = %v", err)
		}
		if err := tp.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown() error = %v", err)
		}

		spans := recorder.Ended()
		if len(spans) != 1 || spans[0].Name() != "kubernetes_live.eks.auth" {
			t.Fatalf("ended spans = %d, want 1 kubernetes_live.eks.auth span", len(spans))
		}
		sp := spans[0]
		if sp.SpanContext().TraceID() != traceID {
			t.Fatalf("trace_id = %s, want %s", sp.SpanContext().TraceID(), traceID)
		}
		if sp.Status().Code == codes.Error {
			t.Fatalf("status = %v, want non-error", sp.Status().Code)
		}
		assertNoUnboundedSpanData(t, sp)
	})

	t.Run("assume_role error", func(t *testing.T) {
		t.Parallel()

		recorder := tracetest.NewSpanRecorder()
		tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

		stub := newAWSK8sStub(t, &stubCluster{name: "ops-qa", denyAssume: true})
		factory := DefaultFactory(
			func(string) string { return "" },
			withEKSDeps(stub.deps()),
			WithLogger(slog.New(slog.NewTextHandler(io.Discard, nil))),
			WithTracer(tp.Tracer(TracerName)),
		)
		if _, err := factory.Client(parentCtx, eksTarget("ops-qa-1", "ops-qa", testRoleARN)); err == nil {
			t.Fatal("Client() error = nil, want assume_role failure")
		}
		if err := tp.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown() error = %v", err)
		}

		spans := recorder.Ended()
		if len(spans) != 1 || spans[0].Name() != "kubernetes_live.eks.auth" {
			t.Fatalf("ended spans = %d, want 1 kubernetes_live.eks.auth span", len(spans))
		}
		sp := spans[0]
		if sp.SpanContext().TraceID() != traceID {
			t.Fatalf("trace_id = %s, want %s", sp.SpanContext().TraceID(), traceID)
		}
		if sp.Status().Code != codes.Error || sp.Status().Description != "eks_auth_assume_role" {
			t.Fatalf("status = (%v, %q), want (codes.Error, eks_auth_assume_role)", sp.Status().Code, sp.Status().Description)
		}
		assertNoUnboundedSpanData(t, sp)
		var sawStage, sawErrClass bool
		for _, attr := range sp.Attributes() {
			if string(attr.Key) == "eks.auth.stage" && attr.Value.AsString() == string(EKSStageAssumeRole) {
				sawStage = true
			}
			if string(attr.Key) == "error.class" && attr.Value.AsString() == "eks_auth_assume_role" {
				sawErrClass = true
			}
		}
		if !sawStage || !sawErrClass {
			t.Fatalf("span missing closed attributes: stage=%v error.class=%v", sawStage, sawErrClass)
		}
	})

	t.Run("error class allowlists", func(t *testing.T) {
		t.Parallel()

		if got := allowEKSAuthStage("secret-stage"); got != "other" {
			t.Fatalf("allowEKSAuthStage(unknown) = %q, want other", got)
		}
		if got := eksAuthErrorClass(context.Canceled); got != "canceled" {
			t.Fatalf("eksAuthErrorClass(Canceled) = %q, want canceled", got)
		}
		if got := eksAuthErrorClass(context.DeadlineExceeded); got != "deadline_exceeded" {
			t.Fatalf("eksAuthErrorClass(DeadlineExceeded) = %q, want deadline_exceeded", got)
		}
		if got := eksAuthErrorClass(ErrEKSAccountMismatch); got != "eks_auth_failed" {
			t.Fatalf("eksAuthErrorClass(other) = %q, want eks_auth_failed", got)
		}
	})
}
