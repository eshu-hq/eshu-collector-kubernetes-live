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
// parent span context, recording codes.Error and eks.auth.stage on failures,
// and never leaking the external ID into span attributes or events.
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
		if sp.Status().Code != codes.Error {
			t.Fatalf("status = %v, want codes.Error", sp.Status().Code)
		}
		var sawStage bool
		for _, attr := range sp.Attributes() {
			if strings.Contains(attr.Value.AsString(), testExternalID) {
				t.Fatalf("span attribute %q leaked external ID", attr.Key)
			}
			if string(attr.Key) == "eks.auth.stage" && attr.Value.AsString() == string(EKSStageAssumeRole) {
				sawStage = true
			}
		}
		if !sawStage {
			t.Fatalf("span missing eks.auth.stage=%q", EKSStageAssumeRole)
		}
		for _, ev := range sp.Events() {
			for _, attr := range ev.Attributes {
				if strings.Contains(attr.Value.AsString(), testExternalID) {
					t.Fatalf("span event %q leaked external ID", ev.Name)
				}
			}
		}
	})
}
