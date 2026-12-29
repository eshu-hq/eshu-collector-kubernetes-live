// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"go.opentelemetry.io/otel/codes"
)

// TestHandlerLogNeverLeaksCassettePathOrFencingToken proves config failures on
// stderr emit only closed-set failure_class and reason codes (no raw Detail)
// so hostile cassette file paths and fencing tokens never appear on stderr or
// in result statuses/facts/telemetry.
func TestHandlerLogNeverLeaksCassettePathOrFencingToken(t *testing.T) {
	t.Parallel()

	t.Run("hostile cassette path", func(t *testing.T) {
		t.Parallel()

		const secretPath = "/var/run/secrets/SECRET-CASSETTE-PATH-9999/cassette.json"
		var stderr bytes.Buffer
		handler := Handler{Log: &stderr}
		result, _, err := handler.HandleWithCursor(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           handlerClaim(),
			Contract:        Contract(),
			Config:          map[string]any{"cassette_file": secretPath},
		})
		if err != nil {
			t.Fatalf("HandleWithCursor() error = %v", err)
		}
		if result.State != sdk.ResultTerminal || result.Statuses[0].FailureClass != FailureInvalidConfig {
			t.Fatalf("result = %+v, want terminal invalid_config", result)
		}
		stdoutBytes, err := json.Marshal(result)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(stderr.String(), "SECRET-CASSETTE-PATH-9999") || strings.Contains(stderr.String(), secretPath) {
			t.Fatalf("stderr leaked cassette path: %s", stderr.String())
		}
		if strings.Contains(string(stdoutBytes), "SECRET-CASSETTE-PATH-9999") || strings.Contains(string(stdoutBytes), secretPath) {
			t.Fatalf("stdout leaked cassette path: %s", string(stdoutBytes))
		}
		var rec map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(stderr.Bytes()), &rec); err != nil {
			t.Fatalf("stderr is not valid JSON: %v (%q)", err, stderr.String())
		}
		if _, hasDetail := rec["detail"]; hasDetail {
			t.Fatalf("stderr log record still carries raw detail field: %v", rec)
		}
		if rec["reason"] != configReasonCassetteLoadFailed {
			t.Fatalf("reason = %v, want %q", rec["reason"], configReasonCassetteLoadFailed)
		}
	})

	t.Run("hostile fencing token", func(t *testing.T) {
		t.Parallel()

		const secretToken = "SECRET-FENCING-TOKEN-8888"
		claim := handlerClaim()
		claim.FencingToken = secretToken
		var stderr bytes.Buffer
		handler := Handler{
			Log:           &stderr,
			ClientFactory: emptyLiveClientFactory{},
		}
		result, _, err := handler.HandleWithCursor(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim,
			Contract:        Contract(),
			Config:          handlerTargetConfig(),
		})
		if err != nil {
			t.Fatalf("HandleWithCursor() error = %v", err)
		}
		if result.State != sdk.ResultTerminal || result.Statuses[0].FailureClass != FailureInvalidConfig {
			t.Fatalf("result = %+v, want terminal invalid_config", result)
		}
		if strings.Contains(stderr.String(), secretToken) {
			t.Fatalf("stderr leaked fencing token: %s", stderr.String())
		}
		statusesJSON, err := json.Marshal(result.Statuses)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(statusesJSON), secretToken) {
			t.Fatalf("result statuses leaked fencing token: %s", string(statusesJSON))
		}
		var rec map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(stderr.Bytes()), &rec); err != nil {
			t.Fatalf("stderr is not valid JSON: %v (%q)", err, stderr.String())
		}
		if _, hasDetail := rec["detail"]; hasDetail {
			t.Fatalf("stderr log record still carries raw detail field: %v", rec)
		}
		if rec["reason"] != configReasonInvalidFencingToken {
			t.Fatalf("reason = %v, want %q", rec["reason"], configReasonInvalidFencingToken)
		}
	})
}

// TestHandlerSpansCarryOnlyClosedSetAttributesAndNoRawErrors proves live
// handler spans never emit cluster_id or raw exception events when a backend
// error contains cluster names, role ARNs, or secrets.
func TestHandlerSpansCarryOnlyClosedSetAttributesAndNoRawErrors(t *testing.T) {
	t.Parallel()

	const (
		secretCluster = "prod-secret-cluster-7721"
		secretRoleARN = "arn:aws:iam::111122223333:role/SECRET-ROLE-7721"
	)
	scopeID, err := kuberneteslive.ClusterScopeID(secretCluster)
	if err != nil {
		t.Fatal(err)
	}
	claim := handlerClaim()
	claim.Scope.ID = scopeID

	var stderr bytes.Buffer
	tracedCtx, rt, recorder := newIsolatedRuntime(t, &stderr, &sdk.TraceContext{Traceparent: testTraceparent})

	handler := Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return &stubLiveClient{
				pingErr: errors.New("cluster " + secretCluster + " denied for " + secretRoleARN),
			}, nil
		}),
		Log:              &stderr,
		Logger:           rt.Logger,
		Tracer:           rt.Tracer(TracerName),
		Meter:            rt.Meter(MeterName),
		CollectTelemetry: rt.CollectTelemetry,
	}

	result, _, err := handler.HandleWithCursor(tracedCtx, Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        Contract(),
		Config: map[string]any{
			"cluster_id": secretCluster,
			"source_uri": "https://kubernetes.default.svc",
		},
	})
	if err != nil {
		t.Fatalf("HandleWithCursor() error = %v", err)
	}
	if err := rt.Shutdown(context.WithoutCancel(tracedCtx)); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if result.State != sdk.ResultRetryable {
		t.Fatalf("State = %q, want retryable", result.State)
	}

	spans := recorder.Ended()
	if len(spans) < 2 {
		t.Fatalf("ended spans = %d, want at least snapshot + api_call", len(spans))
	}
	for _, sp := range spans {
		if sp.Status().Code != codes.Error {
			t.Errorf("span %q status = %v, want codes.Error", sp.Name(), sp.Status().Code)
		}
		if len(sp.Events()) != 0 {
			t.Errorf("span %q recorded %d events (raw RecordError must not be used)", sp.Name(), len(sp.Events()))
		}
		if strings.Contains(sp.Status().Description, secretCluster) || strings.Contains(sp.Status().Description, secretRoleARN) {
			t.Errorf("span %q status description leaked secret: %q", sp.Name(), sp.Status().Description)
		}
		var sawErrClass bool
		for _, attr := range sp.Attributes() {
			k, v := string(attr.Key), attr.Value.AsString()
			if k == "cluster_id" {
				t.Errorf("span %q unexpectedly set cluster_id attribute", sp.Name())
			}
			if strings.Contains(v, secretCluster) || strings.Contains(v, secretRoleARN) {
				t.Errorf("span %q attribute %q=%q leaked secret", sp.Name(), k, v)
			}
			if k == "error.class" && v != "" {
				sawErrClass = true
			}
		}
		if !sawErrClass {
			t.Errorf("span %q missing bounded error.class attribute", sp.Name())
		}
	}
}
