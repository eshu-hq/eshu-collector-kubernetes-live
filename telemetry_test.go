// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
	eshuotel "github.com/eshu-hq/eshu-sdk/otel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

const (
	testTraceID      = "4bf92f3577b34da6a3ce929d0e0e4736"
	testParentSpanID = "00f067aa0ba902b7"
	testTraceparent  = "00-" + testTraceID + "-" + testParentSpanID + "-01"
)

// partialWarningClient extends stubLiveClient with a forbidden deployments
// list so tests exercise partial snapshots, warning metrics, and API call
// metrics together.
type partialWarningClient struct {
	stubLiveClient
}

func (c *partialWarningClient) ListDeployments(context.Context) (kuberneteslive.ListResult[kuberneteslive.WorkloadObject], error) {
	return kuberneteslive.ListResult[kuberneteslive.WorkloadObject]{
		Partial: true,
		Reason:  kuberneteslive.WarningForbiddenResource,
	}, nil
}

func newIsolatedRuntime(t *testing.T, stderr *bytes.Buffer, tc *sdk.TraceContext) (context.Context, *eshuotel.CollectorRuntime, *tracetest.SpanRecorder) {
	t.Helper()
	cfg := NewBootstrapConfig(stderr)
	cfg.DisableGlobalProviders = true
	tracedCtx, rt, err := eshuotel.BootstrapCollector(context.Background(), cfg, sdk.Request{TraceContext: tc})
	if err != nil {
		t.Fatalf("BootstrapCollector() error = %v", err)
	}
	recorder := tracetest.NewSpanRecorder()
	rt.TracerProvider.RegisterSpanProcessor(recorder)
	return tracedCtx, rt, recorder
}

// TestHandleEmitsLiveTelemetryWithExplicitBoundsAndClosedLabels proves a live
// claim wired with eshu-sdk/otel BootstrapCollector emits valid
// Result.Telemetry (with explicit histogram bounds and strictly closed-set
// labels), live kubernetes_live.snapshot and kubernetes_live.api_call spans
// joining W3C traceparent, and canonical stderr JSON logs from Source.Logger.
func TestHandleEmitsLiveTelemetryWithExplicitBoundsAndClosedLabels(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	tc := &sdk.TraceContext{Traceparent: testTraceparent, Tracestate: "eshu=1"}
	tracedCtx, rt, recorder := newIsolatedRuntime(t, &stderr, tc)

	client := &partialWarningClient{
		stubLiveClient: stubLiveClient{
			namespaces: []kuberneteslive.ObjectMeta{cannedNamespace()},
		},
	}
	handler := Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return client, nil
		}),
		Log:              &stderr,
		Logger:           rt.Logger,
		Tracer:           rt.Tracer(TracerName),
		Meter:            rt.Meter(MeterName),
		CollectTelemetry: rt.CollectTelemetry,
	}
	claim := handlerClaim()
	result, _, err := handler.HandleWithCursor(tracedCtx, Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        Contract(),
		Config:          handlerTargetConfig(),
		TraceContext:    tc,
	})
	if err != nil {
		t.Fatalf("HandleWithCursor() error = %v", err)
	}
	if err := rt.Shutdown(context.WithoutCancel(tracedCtx)); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}

	if result.State != sdk.ResultPartial {
		t.Fatalf("State = %q, want partial", result.State)
	}
	if _, err := sdk.NewValidator(Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
	if result.Telemetry == nil {
		t.Fatal("Result.Telemetry = nil, want populated telemetry delta")
	}

	seenCounters := map[string]bool{}
	for _, c := range result.Telemetry.Counters {
		if !strings.HasPrefix(c.Name, MetricsPrefix) {
			t.Errorf("counter %q lacks prefix %q", c.Name, MetricsPrefix)
		}
		seenCounters[c.Name] = true
		for k, v := range c.Labels {
			if strings.Contains(v, "ops-qa-1") || strings.Contains(v, "default") || strings.Contains(v, "https://") {
				t.Errorf("counter %q label %q=%q leaked high-cardinality or URL value", c.Name, k, v)
			}
		}
	}
	for _, want := range []string{
		MetricClaimsTotal,
		MetricFactsEmittedTotal,
		MetricWarningsTotal,
		MetricAPICallsTotal,
	} {
		if !seenCounters[want] {
			t.Errorf("missing counter %q in Result.Telemetry (%+v)", want, result.Telemetry.Counters)
		}
	}

	var sawDuration bool
	wantBounds := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}
	for _, h := range result.Telemetry.Histograms {
		if !strings.HasPrefix(h.Name, MetricsPrefix) {
			t.Errorf("histogram %q lacks prefix %q", h.Name, MetricsPrefix)
		}
		if h.Name == MetricSnapshotDurationSeconds {
			sawDuration = true
			if !slices.Equal(h.Bounds, wantBounds) {
				t.Errorf("duration bounds = %v, want %v", h.Bounds, wantBounds)
			}
			if h.Count != 1 {
				t.Errorf("duration count = %d, want 1", h.Count)
			}
			if h.Labels["mode"] != claimModeLive || h.Labels["outcome"] != string(sdk.ResultPartial) {
				t.Errorf("duration labels = %v, want mode=live outcome=partial", h.Labels)
			}
		}
	}
	if !sawDuration {
		t.Fatalf("missing histogram %q in Result.Telemetry", MetricSnapshotDurationSeconds)
	}

	// Verify spans post-shutdown via tracetest.SpanRecorder.
	spans := recorder.Ended()
	var sawSnapshot, sawPing, sawListDeployments bool
	for _, sp := range spans {
		if got := sp.SpanContext().TraceID().String(); got != testTraceID {
			t.Errorf("span %q trace_id = %q, want %q", sp.Name(), got, testTraceID)
		}
		if sp.Status().Code == codes.Error {
			t.Errorf("span %q unexpectedly ended with Error status", sp.Name())
		}
		switch sp.Name() {
		case "kubernetes_live.snapshot":
			sawSnapshot = true
		case "kubernetes_live.api_call":
			for _, attr := range sp.Attributes() {
				if string(attr.Key) == "operation" && attr.Value.AsString() == "ping" {
					sawPing = true
				}
				if string(attr.Key) == "operation" && attr.Value.AsString() == "list_deployments" {
					sawListDeployments = true
				}
			}
		}
	}
	if !sawSnapshot || !sawPing || !sawListDeployments {
		t.Fatalf("ended spans missing expected names: snapshot=%v ping=%v list_deployments=%v",
			sawSnapshot, sawPing, sawListDeployments)
	}

	// Verify Source.Logger and cursorLogger emitted canonical JSON on stderr
	// with W3C trace correlation.
	var sawSourceLog, sawCursorLog bool
	for _, line := range strings.Split(strings.TrimSpace(stderr.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("stderr line %q is not valid JSON: %v", line, err)
		}
		switch {
		case rec["message"] == "kubernetes live snapshot completed":
			sawSourceLog = true
			assertCanonicalLogFields(t, rec, testTraceID, false)
		case rec["event"] == "scope_cursor":
			sawCursorLog = true
			assertCanonicalLogFields(t, rec, testTraceID, true)
		}
	}
	if !sawSourceLog || !sawCursorLog {
		t.Fatalf("stderr missing canonical logs (source=%v cursor=%v):\n%s", sawSourceLog, sawCursorLog, stderr.String())
	}
}

// TestHandleEnforcesMaxResultBytesAfterAttachingTelemetry proves MaxResultBytes
// is enforced after attaching Result.Telemetry: when facts fit on their own
// but telemetry pushes the wire payload past MaxResultBytes, Result.Telemetry
// is dropped with a bounded canonical stderr WARN so facts survive within budget.
func TestHandleEnforcesMaxResultBytesAfterAttachingTelemetry(t *testing.T) {
	t.Parallel()

	runWithCap := func(maxResultBytes int) (sdk.Result, *scopecursor.Update, string) {
		var stderr bytes.Buffer
		tracedCtx, rt, _ := newIsolatedRuntime(t, &stderr, nil)
		defer func() { _ = rt.Shutdown(context.WithoutCancel(tracedCtx)) }()

		handler := Handler{
			Now: func() time.Time { return time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC) },
			ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
				return &stubLiveClient{namespaces: []kuberneteslive.ObjectMeta{cannedNamespace()}}, nil
			}),
			Log:              &stderr,
			Logger:           rt.Logger,
			Tracer:           rt.Tracer(TracerName),
			Meter:            rt.Meter(MeterName),
			CollectTelemetry: rt.CollectTelemetry,
			Limits: ResourceUse{
				MaxRecordsPerClaim:  50_000,
				MaxPayloadBytes:     1 << 20,
				MaxResultBytes:      maxResultBytes,
				ClaimTimeoutSeconds: 300,
			},
		}
		claim := handlerClaim()
		claim.Deadline = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
		res, upd, err := handler.HandleWithCursor(tracedCtx, Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim,
			Contract:        Contract(),
			Config:          handlerTargetConfig(),
		})
		if err != nil {
			t.Fatalf("HandleWithCursor() error = %v", err)
		}
		return res, upd, stderr.String()
	}

	fullRes, fullUpd, _ := runWithCap(3 << 20)
	if fullRes.Telemetry == nil {
		t.Fatal("baseline run did not attach Result.Telemetry")
	}
	withTelBytes, err := scopecursor.MarshalResult(fullRes, fullUpd)
	if err != nil {
		t.Fatalf("MarshalResult(with telemetry) error = %v", err)
	}
	withoutTel := fullRes
	withoutTel.Telemetry = nil
	withoutTelBytes, err := scopecursor.MarshalResult(withoutTel, fullUpd)
	if err != nil {
		t.Fatalf("MarshalResult(without telemetry) error = %v", err)
	}
	if len(withTelBytes) <= len(withoutTelBytes) {
		t.Fatalf("expected telemetry to increase size: with=%d without=%d", len(withTelBytes), len(withoutTelBytes))
	}

	// Pick a tight budget that fits the facts + cursor, but NOT telemetry.
	tightCap := len(withoutTelBytes) + 16
	if tightCap >= len(withTelBytes) {
		tightCap = len(withoutTelBytes)
	}
	boundedRes, boundedUpd, stderrText := runWithCap(tightCap)
	if boundedRes.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete (facts must survive)", boundedRes.State)
	}
	if len(boundedRes.Facts) != len(fullRes.Facts) {
		t.Fatalf("Facts = %d, want %d", len(boundedRes.Facts), len(fullRes.Facts))
	}
	if boundedRes.Telemetry != nil {
		t.Fatalf("Result.Telemetry = %+v, want nil after overflow drop", boundedRes.Telemetry)
	}
	finalBytes, err := scopecursor.MarshalResult(boundedRes, boundedUpd)
	if err != nil {
		t.Fatalf("MarshalResult(final) error = %v", err)
	}
	if len(finalBytes) > tightCap {
		t.Fatalf("final encoded bytes = %d, exceeds tightCap %d", len(finalBytes), tightCap)
	}

	var sawWarn bool
	for _, line := range strings.Split(strings.TrimSpace(stderrText), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("stderr line %q invalid JSON: %v", line, err)
		}
		if rec["severity_text"] == "WARN" && rec["reason"] == FailureResultBudget {
			sawWarn = true
		}
	}
	if !sawWarn {
		t.Fatalf("stderr missing canonical WARN for dropped telemetry:\n%s", stderrText)
	}
}

// TestHandleCanceledContextExportsTelemetryAndRecordsErrorSpan proves canceled
// claims still pass context.WithoutCancel(ctx) to CollectTelemetry and
// Shutdown, exporting the canceled claim delta and flushing error spans.
func TestHandleCanceledContextExportsTelemetryAndRecordsErrorSpan(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	tracedCtx, rt, recorder := newIsolatedRuntime(t, &stderr, &sdk.TraceContext{Traceparent: testTraceparent})

	ctx, cancel := context.WithCancel(tracedCtx)
	cancel()

	var collectSawActiveCtx bool
	var collectedDelta *sdk.Telemetry
	handler := Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return &blockingClient{}, nil
		}),
		Log:    &stderr,
		Logger: rt.Logger,
		Tracer: rt.Tracer(TracerName),
		Meter:  rt.Meter(MeterName),
		CollectTelemetry: func(collectCtx context.Context) (*sdk.Telemetry, error) {
			collectSawActiveCtx = collectCtx.Err() == nil
			tel, err := rt.CollectTelemetry(collectCtx)
			collectedDelta = tel
			return tel, err
		},
	}

	_, _, err := handler.HandleWithCursor(ctx, Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           handlerClaim(),
		Contract:        Contract(),
		Config:          handlerTargetConfig(),
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("HandleWithCursor() error = %v, want context.Canceled", err)
	}
	if err := rt.Shutdown(context.WithoutCancel(ctx)); err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	if !collectSawActiveCtx {
		t.Fatal("CollectTelemetry received a canceled context, want context.WithoutCancel(ctx)")
	}
	if collectedDelta == nil {
		t.Fatal("canceled claim produced nil telemetry delta, want canceled claim metrics")
	}

	var sawCanceledClaim bool
	for _, c := range collectedDelta.Counters {
		if c.Name == MetricClaimsTotal &&
			c.Labels["outcome"] == claimOutcomeCanceled &&
			c.Labels["failure_class"] == failureClassCanceled &&
			c.Value == 1 {
			sawCanceledClaim = true
		}
	}
	if !sawCanceledClaim {
		t.Fatalf("canceled claim counter missing: %+v", collectedDelta.Counters)
	}

	var sawErrSnapshot bool
	for _, sp := range recorder.Ended() {
		if sp.Name() == "kubernetes_live.snapshot" && sp.Status().Code == codes.Error {
			sawErrSnapshot = true
		}
	}
	if !sawErrSnapshot {
		t.Fatalf("expected kubernetes_live.snapshot span with codes.Error, got %d spans", len(recorder.Ended()))
	}
}

// TestAttachTelemetryLogsBoundedWarnOnCollectError proves a CollectTelemetry
// error never fails the claim and never echoes raw URLs or secrets to stderr.
func TestAttachTelemetryLogsBoundedWarnOnCollectError(t *testing.T) {
	t.Parallel()

	const secretMarker = "SECRET-OTLP-TOKEN-9911"
	var stderr bytes.Buffer
	tracedCtx, rt, _ := newIsolatedRuntime(t, &stderr, nil)
	defer func() { _ = rt.Shutdown(context.WithoutCancel(tracedCtx)) }()

	handler := Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return &stubLiveClient{namespaces: []kuberneteslive.ObjectMeta{cannedNamespace()}}, nil
		}),
		Log:    &stderr,
		Logger: rt.Logger,
		Meter:  rt.Meter(MeterName),
		CollectTelemetry: func(context.Context) (*sdk.Telemetry, error) {
			return nil, errors.New("https://user:" + secretMarker + "@otlp.internal:4317 failed")
		},
	}

	result, _, err := handler.HandleWithCursor(tracedCtx, Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           handlerClaim(),
		Contract:        Contract(),
		Config:          handlerTargetConfig(),
	})
	if err != nil {
		t.Fatalf("HandleWithCursor() error = %v", err)
	}
	if result.State != sdk.ResultComplete || len(result.Facts) != 1 {
		t.Fatalf("State=%q facts=%d, want complete with 1 fact", result.State, len(result.Facts))
	}
	if result.Telemetry != nil {
		t.Fatalf("Result.Telemetry = %+v, want nil on collect error", result.Telemetry)
	}
	if strings.Contains(stderr.String(), secretMarker) {
		t.Fatalf("stderr leaked raw error/secret: %s", stderr.String())
	}
	if !strings.Contains(stderr.String(), `"reason":"collect_telemetry_failed"`) {
		t.Fatalf("stderr missing bounded collect_telemetry_failed warning: %s", stderr.String())
	}
}

func TestClosedSetLabelAllowlists(t *testing.T) {
	t.Parallel()

	checks := []struct {
		name string
		got  string
		want string
	}{
		{"mode valid", allowClaimMode("live"), "live"},
		{"mode untrusted", allowClaimMode("prod-cluster-1"), claimModeUnknown},
		{"outcome valid", allowClaimOutcome("complete"), "complete"},
		{"outcome untrusted", allowClaimOutcome("secret-value"), labelValueOther},
		{"failure empty", allowFailureClass(""), failureClassNone},
		{"failure valid", allowFailureClass(FailureCollection), FailureCollection},
		{"failure untrusted", allowFailureClass("Bearer eyJsecret"), labelValueOther},
		{"fact_kind valid", allowFactKind(FactKindPodTemplate), FactKindPodTemplate},
		{"fact_kind untrusted", allowFactKind("pod/my-secret-pod"), labelValueOther},
		{"warning_kind valid", allowWarningKind(FactKindWarning), FactKindWarning},
		{"warning_kind untrusted", allowWarningKind("arbitrary"), labelValueOther},
		{"warning_reason valid", allowWarningReason(kuberneteslive.WarningForbiddenResource), kuberneteslive.WarningForbiddenResource},
		{"warning_reason untrusted", allowWarningReason("namespace/payments/pod/checkout"), labelValueOther},
		{"api_op valid", allowAPIOperation("list_deployments"), "list_deployments"},
		{"api_op untrusted", allowAPIOperation("https://api.cluster.local/secrets"), labelValueOther},
	}
	for _, tc := range checks {
		if tc.got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, tc.got, tc.want)
		}
	}
}

func TestParseRequestTraceContextAndVersion(t *testing.T) {
	t.Parallel()

	if got := ComponentVersion(); got != "0.3.2" {
		t.Fatalf("ComponentVersion() = %q, want 0.3.2", got)
	}

	valid := encodeTestRequest(t, func(doc map[string]any) {
		doc["trace_context"] = map[string]any{
			"traceparent": testTraceparent,
			"tracestate":  "vendor=value",
		}
	})
	req, err := ParseRequest(strings.NewReader(valid))
	if err != nil {
		t.Fatalf("ParseRequest(valid trace_context) error = %v", err)
	}
	if req.TraceContext == nil || req.TraceContext.Traceparent != testTraceparent {
		t.Fatalf("TraceContext = %+v, want %q", req.TraceContext, testTraceparent)
	}
	sdkReq := req.SDKRequest()
	if sdkReq.TraceContext == nil || sdkReq.TraceContext.Traceparent != testTraceparent {
		t.Fatalf("SDKRequest().TraceContext = %+v", sdkReq.TraceContext)
	}

	const marker = "SECRET-TRACE-9876"
	invalid := encodeTestRequest(t, func(doc map[string]any) {
		doc["trace_context"] = map[string]any{
			"traceparent": marker,
		}
	})
	_, err = ParseRequest(strings.NewReader(invalid))
	if err == nil {
		t.Fatal("ParseRequest(invalid trace_context) error = nil, want rejection")
	}
	if strings.Contains(err.Error(), marker) {
		t.Fatalf("ParseRequest error echoed untrusted traceparent: %v", err)
	}
}
