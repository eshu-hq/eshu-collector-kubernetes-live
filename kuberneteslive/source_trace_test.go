// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"context"
	"errors"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestSourceSpansUseClosedSetAttributesAndBoundedErrors(t *testing.T) {
	t.Parallel()

	const (
		secretCluster = "cluster-SECRET-NAME-4401"
		secretARN     = "arn:aws:iam::111122223333:role/SECRET-ROLE-4401"
	)

	cases := []struct {
		name           string
		err            error
		wantSnapClass  string
		wantAPIClass   string
		checkAPISpan   bool
		failAtClientFn bool
	}{
		{
			name:          "generic ping error",
			err:           errors.New("dial " + secretCluster + " with " + secretARN),
			wantSnapClass: "collection_failed",
			wantAPIClass:  "api_error",
			checkAPISpan:  true,
		},
		{
			name:          "canceled ping error",
			err:           context.Canceled,
			wantSnapClass: "canceled",
			wantAPIClass:  "canceled",
			checkAPISpan:  true,
		},
		{
			name:          "deadline exceeded ping error",
			err:           context.DeadlineExceeded,
			wantSnapClass: "deadline_exceeded",
			wantAPIClass:  "deadline_exceeded",
			checkAPISpan:  true,
		},
		{
			name:           "client factory error",
			err:            errors.New("eks auth failed for " + secretCluster + " " + secretARN),
			wantSnapClass:  "collection_failed",
			failAtClientFn: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			recorder := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

			src := &Source{
				Config: Config{
					CollectorInstanceID: "inst-1",
					Clusters: []ClusterTarget{{
						ClusterID: secretCluster,
						SourceURI: "https://kubernetes.default.svc",
					}},
				},
				Tracer: tp.Tracer("test"),
				ClientFactory: ClientFactoryFunc(func(context.Context, ClusterTarget) (Client, error) {
					if tc.failAtClientFn {
						return nil, tc.err
					}
					return &fakeClient{pingErr: tc.err}, nil
				}),
			}

			if _, _, err := src.Next(context.Background()); err == nil {
				t.Fatal("Next() error = nil, want error")
			}
			if err := tp.Shutdown(context.Background()); err != nil {
				t.Fatal(err)
			}

			var sawSnap, sawAPI bool
			for _, sp := range recorder.Ended() {
				if len(sp.Events()) != 0 {
					t.Errorf("span %q recorded %d events, want 0 (no RecordError)", sp.Name(), len(sp.Events()))
				}
				if sp.Status().Code != codes.Error {
					t.Errorf("span %q status = %v, want codes.Error", sp.Name(), sp.Status().Code)
				}
				attrs := map[string]string{}
				for _, a := range sp.Attributes() {
					k, v := string(a.Key), a.Value.AsString()
					attrs[k] = v
					if k == "cluster_id" {
						t.Errorf("span %q unexpectedly carries cluster_id attribute", sp.Name())
					}
					if strings.Contains(v, secretCluster) || strings.Contains(v, secretARN) {
						t.Errorf("span %q attribute %q=%q leaked secret", sp.Name(), k, v)
					}
				}
				if strings.Contains(sp.Status().Description, secretCluster) || strings.Contains(sp.Status().Description, secretARN) {
					t.Errorf("span %q status description leaked secret: %q", sp.Name(), sp.Status().Description)
				}
				switch sp.Name() {
				case "kubernetes_live.snapshot":
					sawSnap = true
					if attrs["error.class"] != tc.wantSnapClass || sp.Status().Description != tc.wantSnapClass {
						t.Errorf("snapshot error.class=%q desc=%q, want %q", attrs["error.class"], sp.Status().Description, tc.wantSnapClass)
					}
				case "kubernetes_live.api_call":
					sawAPI = true
					if attrs["operation"] != "ping" {
						t.Errorf("api_call operation=%q, want ping", attrs["operation"])
					}
					if attrs["error.class"] != tc.wantAPIClass || sp.Status().Description != tc.wantAPIClass {
						t.Errorf("api_call error.class=%q desc=%q, want %q", attrs["error.class"], sp.Status().Description, tc.wantAPIClass)
					}
				}
			}
			if !sawSnap {
				t.Fatal("missing kubernetes_live.snapshot span")
			}
			if tc.checkAPISpan && !sawAPI {
				t.Fatal("missing kubernetes_live.api_call span")
			}
		})
	}
}

func TestRecordAPICallEnforcesClosedOperationAllowlist(t *testing.T) {
	t.Parallel()

	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))

	const hostileOp = "https://user:SECRET-OP-5511@cluster.internal/secrets"
	var observedOp string
	src := &Source{
		Tracer: tp.Tracer("test"),
		OnAPICall: func(_ context.Context, op string, _ error) {
			observedOp = op
		},
	}

	if err := src.recordAPICall(context.Background(), hostileOp, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("recordAPICall() error = %v", err)
	}
	if err := tp.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if observedOp != "other" {
		t.Fatalf("OnAPICall operation = %q, want %q", observedOp, "other")
	}
	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("ended spans = %d, want 1", len(spans))
	}
	var gotOp string
	for _, a := range spans[0].Attributes() {
		if string(a.Key) == "operation" {
			gotOp = a.Value.AsString()
		}
		if strings.Contains(a.Value.AsString(), "SECRET-OP-5511") {
			t.Fatalf("span attribute %q leaked hostile operation", a.Key)
		}
	}
	if gotOp != "other" {
		t.Fatalf("span operation = %q, want %q", gotOp, "other")
	}
}
