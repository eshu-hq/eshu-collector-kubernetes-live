// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Handler runs one claim. The zero value is usable: it reads the wall clock
// and the activation config carries the cluster target, so no environment
// lookup happens on the config path (cluster auth stays behind the client
// factory seam). The client factory has no default: without a live cluster
// backend the handler reports terminal collection_failed, never
// invalid_config, so a request that reaches that class proves the host
// envelope decoded and the scope matched. The binary wires
// clientgo.DefaultFactory as the live backend; a directly built Handler
// keeps the terminal guard until a factory is set.
type Handler struct {
	// Now supplies the clock; nil selects time.Now.
	Now func() time.Time
	// ClientFactory builds read-only cluster clients; nil reports terminal
	// collection_failed. Tests inject fakes here.
	ClientFactory kuberneteslive.ClientFactory
	// Log receives the bounded JSON diagnostic lines of one claim (one claim
	// line, plus one scope_cursor decision line for a committed
	// complete/partial/unchanged result — none for retryable or terminal
	// failures — plus one ignored_invalid line when a malformed host cursor
	// was injected); nil discards them. The binary points it at stderr, which
	// the extension host's process runner does not surface (it keeps only a
	// byte count), so the lines help a local run and a test, not an operator
	// in production.
	Log io.Writer
	// Logger receives canonical structured JSON logs from kuberneteslive.Source
	// and telemetry warnings (wired to eshu-sdk/otel rt.Logger on stderr in the
	// binary). Nil leaves Source.Logger nil.
	Logger *slog.Logger
	// Tracer records OpenTelemetry spans for kuberneteslive.Source
	// (kubernetes_live.snapshot and kubernetes_live.api_call). Nil disables
	// span emission.
	Tracer trace.Tracer
	// Meter records bounded eshu_dp_kubernetes_live_* OTEL metrics. Nil
	// disables in-process metric recording.
	Meter metric.Meter
	// CollectTelemetry reads recorded in-process metrics into
	// sdk.Result.Telemetry (typically eshu-sdk/otel CollectorRuntime.CollectTelemetry).
	// When set, HandleWithCursor attaches Result.Telemetry and enforces
	// MaxResultBytes after attachment, dropping Result.Telemetry with a bounded
	// WARN log if telemetry alone would exceed the result byte cap.
	CollectTelemetry func(context.Context) (*sdk.Telemetry, error)
	// Limits bounds one claim's emission; the zero value selects defaults.
	Limits ResourceUse
}

func (h Handler) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

func (h Handler) limits() ResourceUse {
	return h.Limits.withDefaults()
}

// Handle collects the cluster named by the claim and returns the SDK result
// the host validates and commits. It is HandleWithCursor without the cursor
// update: callers that write the stdio result must use HandleWithCursor so the
// host receives the top-level cursor object.
func (h Handler) Handle(ctx context.Context, request Request) (sdk.Result, error) {
	result, _, err := h.HandleWithCursor(ctx, request)
	return result, err
}

// HandleWithCursor collects the cluster named by the claim and returns the SDK
// result plus the optional host scope cursor update to encode beside it. It
// never returns facts together with a failure state, never lets a credential
// into a result or cursor, and echoes the claim unchanged so the host's
// identity check passes. Retryable and terminal results never carry a cursor.
// A host cancellation returns an error instead of a result so nothing commits
// for a dead claim.
func (h Handler) HandleWithCursor(ctx context.Context, request Request) (sdk.Result, *scopecursor.Update, error) {
	started := h.now()
	metrics := newClaimMetrics(h.Meter)
	// Release E step 1: host_scope_cursor is extracted before strict config
	// decoding. A malformed value fails open to a full scan with one bounded
	// diagnostic line, never a failed claim.
	var cursor hostCursor
	cursor, request.Config = extractHostCursor(request.Config)
	if cursor.invalidReason != "" {
		scopecursor.LogDecisionContext(ctx, h.cursorLogger(), scopecursor.DecisionIgnoredInvalid, cursor.invalidReason)
	}
	result, update, mode, limits, err := h.handle(ctx, request, started, cursor, metrics)
	if err != nil {
		metrics.recordClaim(ctx, mode, claimOutcomeCanceled, failureClassCanceled, h.now().Sub(started))
		h.collectTelemetryCanceled(ctx)
		return sdk.Result{}, nil, err
	}
	metrics.recordClaim(ctx, mode, string(result.State), resultFailureClass(result), h.now().Sub(started))
	metrics.recordFacts(ctx, result.Facts)
	h.attachTelemetry(ctx, &result, update, limits)
	return result, update, nil
}

func (h Handler) handle(
	ctx context.Context,
	request Request,
	started time.Time,
	cursor hostCursor,
	metrics *claimMetrics,
) (sdk.Result, *scopecursor.Update, string, ResourceUse, error) {
	claim := request.Claim
	defaultLimits := h.limits()
	// A cassette selection short-circuits the live path: replay serves the
	// recorded scope credential-free, so the client factory guard below never
	// applies and no cluster backend is touched.
	if replay, ok, err := decodeCassetteRef(request.Config); err != nil {
		h.logConfigFailure(claim, configReasonInvalidCassette)
		return budgetResult(claim, started, FailureInvalidConfig), nil, claimModeReplay, defaultLimits, nil
	} else if ok {
		result, update, limits, err := h.handleReplay(ctx, claim, started, replay, request.Config, cursor)
		return result, update, claimModeReplay, limits, err
	}
	target, configLimits, err := resolveTarget(request.Config, claim.Scope.ID)
	if err != nil {
		h.logConfigFailure(claim, configReasonInvalidTarget)
		return budgetResult(claim, started, FailureInvalidConfig), nil, claimModeLive, defaultLimits, nil
	}
	// The activation's limits win where set; the handler value fills the
	// gaps, then the built-in defaults.
	limits := configLimits.overlay(defaultLimits)
	token, err := fencingToken(claim.FencingToken)
	if err != nil {
		h.logConfigFailure(claim, configReasonInvalidFencingToken)
		return budgetResult(claim, started, FailureInvalidConfig), nil, claimModeLive, limits, nil
	}
	if token == 0 {
		token = target.FencingToken
	}
	// The snapshot stamps the target fencing token; the claim token wins when
	// the activation left the target at zero.
	target.FencingToken = token
	runCtx, cancel, ok := claimContext(ctx, claim, started, limits)
	defer cancel()
	if !ok {
		h.logFailure(claim, FailureClaimDeadline)
		return failureResult(claim, started, Failure{Class: FailureClaimDeadline}, 0), nil, claimModeLive, limits, nil
	}
	if h.ClientFactory == nil {
		h.logFailure(claim, FailureCollection)
		return failureResult(claim, started, Failure{Class: FailureCollection, Terminal: true}, 0), nil, claimModeLive, limits, nil
	}
	source := kuberneteslive.Source{
		Config: kuberneteslive.Config{
			CollectorInstanceID: claim.InstanceID,
			Clusters:            []kuberneteslive.ClusterTarget{target},
		},
		ClientFactory: h.ClientFactory,
		Tracer:        h.Tracer,
		Logger:        h.Logger,
		Clock:         h.Now,
	}
	if metrics != nil {
		source.OnAPICall = metrics.recordAPICall
	}
	collected, matched, err := source.Next(runCtx)
	if err != nil || stoppedAtClaimDeadline(runCtx) {
		if runCtx.Err() != nil && !stoppedAtClaimDeadline(runCtx) && ctx.Err() != nil {
			return sdk.Result{}, nil, claimModeLive, limits, ctx.Err()
		}
		failure := Failure{Class: FailureCollection}
		if stoppedAtClaimDeadline(runCtx) {
			failure = Failure{Class: FailureClaimDeadline}
		}
		latency := h.now().Sub(started)
		h.logFailure(claim, failure.Class)
		return failureResult(claim, started, failure, latency), nil, claimModeLive, limits, nil
	}
	if !matched {
		h.logConfigFailure(claim, configReasonClusterNotYielded)
		return budgetResult(claim, started, FailureInvalidConfig), nil, claimModeLive, limits, nil
	}
	plan := cursorPlan{cursor: cursor, fingerprint: liveConfigFingerprint(claim, target, limits)}
	result, update := h.completeResult(ctx, claim, collected, started, limits, plan)
	return result, update, claimModeLive, limits, nil
}

// handleReplay serves one claim from a pre-recorded cassette: it loads the
// file, replays the one scope the claim names, and completes the result on
// the same budgets-and-status path as a live snapshot. There is no commit
// boundary on this side — the host commits the returned result — so parity
// with the in-tree cassette source is proved at sdk.Result level. Record
// capture is deliberately absent here: without a cluster there is nothing to
// capture, and the stdio claim plane returns one result with no artifact
// egress for a cassette, so recording stays in-tree.
func (h Handler) handleReplay(
	ctx context.Context,
	claim sdk.Claim,
	started time.Time,
	replay cassetteRef,
	raw map[string]any,
	cursor hostCursor,
) (sdk.Result, *scopecursor.Update, ResourceUse, error) {
	defaultLimits := h.limits()
	topLimits, err := decodeTopLevelLimits(raw["limits"])
	if err != nil {
		h.logConfigFailure(claim, configReasonInvalidLimits)
		return budgetResult(claim, started, FailureInvalidConfig), nil, defaultLimits, nil
	}
	limits := topLimits.overlay(defaultLimits)
	runCtx, cancel, ok := claimContext(ctx, claim, started, limits)
	defer cancel()
	if !ok {
		h.logFailure(claim, FailureClaimDeadline)
		return failureResult(claim, started, Failure{Class: FailureClaimDeadline}, 0), nil, limits, nil
	}
	file, err := kuberneteslive.LoadFile(replay.Path)
	if err != nil {
		h.logConfigFailure(claim, configReasonCassetteLoadFailed)
		return budgetResult(claim, started, FailureInvalidConfig), nil, limits, nil
	}
	collected, err := kuberneteslive.ReplayClaimedScope(file, claim.Scope.ID)
	if err != nil {
		h.logConfigFailure(claim, configReasonCassetteScopeMissing)
		return budgetResult(claim, started, FailureInvalidConfig), nil, limits, nil
	}
	if stoppedAtClaimDeadline(runCtx) {
		h.logFailure(claim, FailureClaimDeadline)
		return failureResult(claim, started, Failure{Class: FailureClaimDeadline}, 0), nil, limits, nil
	}
	plan := cursorPlan{cursor: cursor, fingerprint: replayConfigFingerprint(claim, replay, limits)}
	result, update := h.completeResult(ctx, claim, collected, started, limits, plan)
	return result, update, limits, nil
}

// attachTelemetry snapshots recorded in-process OTEL metrics into
// result.Telemetry using context.WithoutCancel(ctx) and enforces
// limits.MaxResultBytes after attachment. If attaching telemetry pushes the
// encoded result over MaxResultBytes, Result.Telemetry is dropped with a
// bounded canonical stderr WARN so collected facts survive within budget.
func (h Handler) attachTelemetry(
	ctx context.Context,
	result *sdk.Result,
	update *scopecursor.Update,
	limits ResourceUse,
) {
	if h.CollectTelemetry == nil {
		return
	}
	collectCtx := context.WithoutCancel(ctx)
	telemetry, err := h.CollectTelemetry(collectCtx)
	if err != nil {
		h.warnTelemetry(collectCtx, "collector telemetry collection failed",
			slog.String("reason", "collect_telemetry_failed"))
		return
	}
	if telemetry == nil {
		return
	}
	result.Telemetry = telemetry
	encoded, err := scopecursor.MarshalResult(*result, update)
	if err != nil || len(encoded) > limits.MaxResultBytes {
		result.Telemetry = nil
		h.warnTelemetry(collectCtx, "dropping result telemetry to stay within max_result_bytes budget",
			slog.String("reason", "result_budget_exceeded"),
			slog.Int("max_result_bytes", limits.MaxResultBytes),
			slog.Int("encoded_bytes", len(encoded)),
		)
	}
}

func (h Handler) collectTelemetryCanceled(ctx context.Context) {
	if h.CollectTelemetry == nil {
		return
	}
	collectCtx := context.WithoutCancel(ctx)
	if _, err := h.CollectTelemetry(collectCtx); err != nil {
		h.warnTelemetry(collectCtx, "collector telemetry collection failed",
			slog.String("reason", "collect_telemetry_failed"))
	}
}

func (h Handler) warnTelemetry(ctx context.Context, msg string, attrs ...slog.Attr) {
	if h.Logger != nil {
		h.Logger.LogAttrs(ctx, slog.LevelWarn, msg, attrs...)
		return
	}
	if h.Log == nil {
		return
	}
	record := map[string]any{"level": "WARN", "msg": msg}
	for _, attr := range attrs {
		record[attr.Key] = attr.Value.Any()
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(h.Log, "%s\n", strings.TrimSpace(string(encoded)))
}

func (h Handler) cursorLogger() *slog.Logger {
	if h.Logger != nil {
		return h.Logger
	}
	if h.Log != nil {
		return slog.New(slog.NewJSONHandler(h.Log, nil))
	}
	return nil
}

// completeResult builds the budgeted SDK result for one snapshot and then
// decides its cursor. Budget failures return terminal with no cursor; a
// result that passes every budget reaches applyHostCursor, which may replace
// it with the zero-fact unchanged outcome.
func (h Handler) completeResult(
	ctx context.Context,
	claim sdk.Claim,
	collected kuberneteslive.CollectedSnapshot,
	started time.Time,
	limits ResourceUse,
	plan cursorPlan,
) (sdk.Result, *scopecursor.Update) {
	result, err := kuberneteslive.ToSDKResult(claim, collected)
	if err != nil {
		h.logConfigFailure(claim, configReasonInvalidResultMapping)
		return budgetResult(claim, started, FailureInvalidConfig), nil
	}
	// The claim owns the generation at the satellite boundary: the host
	// plans the claim before the scan, so the result echoes the claim
	// generation on itself and on every fact ref (the SDK validator
	// requires both). The snapshot's internal generation
	// (cluster+observedAt) is the evidence timestamp, kept as ObservedAt.
	// Stable keys are unaffected: they derive from object identity, never
	// the generation.
	result.Generation.ID = claim.GenerationID
	for i := range result.Facts {
		result.Facts[i].SourceRef.GenerationID = claim.GenerationID
	}
	facts := result.Facts
	if class := checkBudgets(facts, limits); class != "" {
		h.logFailure(claim, class)
		return budgetResult(claim, started, class), nil
	}
	latency := h.now().Sub(started)
	if collected.Partial {
		result.State = sdk.ResultPartial
		result.Statuses = []sdk.Status{{
			Class: sdk.StatusWarning, Partial: true,
			WarningCount: countWarnings(collected.Envelopes), FactCount: len(facts),
		}}
	} else {
		result.Statuses = []sdk.Status{{
			Class: sdk.StatusComplete, FactCount: len(facts),
			SourceLatencyMS: latencyMillis(latency),
		}}
	}
	if encoded, err := json.Marshal(result); err != nil || len(encoded) > limits.MaxResultBytes {
		h.logFailure(claim, FailureResultBudget)
		return budgetResult(claim, started, FailureResultBudget), nil
	}
	result, update := applyHostCursor(ctx, result, plan, h.now(), h.cursorLogger())
	h.logSuccess(claim, result)
	return result, update
}

// checkBudgets returns the failure class of the first exhausted bound, or "".
func checkBudgets(facts []sdk.Fact, limits ResourceUse) string {
	if len(facts) > limits.MaxRecordsPerClaim {
		return FailureRecordBudget
	}
	for _, fact := range facts {
		encoded, err := json.Marshal(fact.Payload)
		if err != nil || len(encoded) > limits.MaxPayloadBytes {
			return FailurePayloadBudget
		}
	}
	return ""
}

// countWarnings counts warning facts in one snapshot for the partial status.
// Both warning kinds count: mirroring kuberneteslive.countWarnings keeps the
// satellite status in agreement with the replayed snapshot, so a secrets-only
// warning snapshot reports its warnings instead of partial-with-zero.
func countWarnings(envelopes []kuberneteslive.Envelope) int {
	warnings := 0
	for _, envelope := range envelopes {
		if envelope.FactKind == FactKindWarning ||
			envelope.FactKind == FactKindSecretsIAMCoverageWarning {
			warnings++
		}
	}
	return warnings
}

// Closed-set config failure reasons written to stderr logLine.Reason. Raw
// error strings are never logged so cassette file paths, fencing tokens, and
// untrusted config values cannot leak to stderr.
const (
	configReasonInvalidCassette      = "invalid_cassette_config"
	configReasonInvalidTarget        = "invalid_target_config"
	configReasonInvalidFencingToken  = "invalid_fencing_token"
	configReasonClusterNotYielded    = "cluster_not_yielded"
	configReasonInvalidLimits        = "invalid_limits"
	configReasonCassetteLoadFailed   = "cassette_load_failed"
	configReasonCassetteScopeMissing = "cassette_scope_not_found"
	configReasonInvalidResultMapping = "invalid_result_mapping"
)

// logLine is the bounded diagnostic record written to stderr. Every field is
// a counter or a fixed-vocabulary token; none carries a URL, a path, a body,
// or a secret.
type logLine struct {
	Event        string `json:"event"`
	Outcome      string `json:"outcome"`
	ScopeID      string `json:"scope_id"`
	GenerationID string `json:"generation_id"`
	WorkItemID   string `json:"work_item_id"`
	Attempt      int    `json:"attempt"`
	FailureClass string `json:"failure_class,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Facts        int    `json:"facts,omitempty"`
}

func (h Handler) logFailure(claim sdk.Claim, class string) {
	h.emit(logLine{
		Event: "kubernetes_live.claim", Outcome: "failure", ScopeID: claim.Scope.ID, GenerationID: claim.GenerationID,
		WorkItemID: claim.WorkItemID, Attempt: claim.Attempt, FailureClass: class,
	})
}

func (h Handler) logConfigFailure(claim sdk.Claim, reason string) {
	h.emit(logLine{
		Event: "kubernetes_live.claim", Outcome: "failure", ScopeID: claim.Scope.ID, GenerationID: claim.GenerationID,
		WorkItemID: claim.WorkItemID, Attempt: claim.Attempt, FailureClass: FailureInvalidConfig,
		Reason: reason,
	})
}

func (h Handler) logSuccess(claim sdk.Claim, result sdk.Result) {
	h.emit(logLine{
		Event: "kubernetes_live.claim", Outcome: string(result.State), ScopeID: claim.Scope.ID, GenerationID: claim.GenerationID,
		WorkItemID: claim.WorkItemID, Attempt: claim.Attempt, Facts: len(result.Facts),
	})
}

func (h Handler) emit(line logLine) {
	if h.Log == nil {
		return
	}
	encoded, err := json.Marshal(line)
	if err != nil {
		return
	}
	_, _ = fmt.Fprintf(h.Log, "%s\n", strings.TrimSpace(string(encoded)))
}
