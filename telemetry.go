// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	eshuotel "github.com/eshu-hq/eshu-sdk/otel"
	"github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

const (
	// ServiceName is the canonical OpenTelemetry service.name resource
	// attribute for the Kubernetes live collector process.
	ServiceName = "eshu-collector-kubernetes-live"
	// TracerName is the OpenTelemetry instrumentation scope name for collector
	// spans emitted by this module.
	TracerName = "github.com/eshu-hq/eshu-collector-kubernetes-live"
	// MeterName is the OpenTelemetry instrumentation scope name for collector
	// metrics emitted in Result.Telemetry.
	MeterName = "github.com/eshu-hq/eshu-collector-kubernetes-live"
)

// Bounded metric names emitted under MetricsPrefix ("eshu_dp_kubernetes_live_").
const (
	// MetricClaimsTotal counts handled claims by closed-set mode, outcome, and
	// failure_class labels.
	MetricClaimsTotal = MetricsPrefix + "claims_total"
	// MetricFactsEmittedTotal counts emitted facts by closed-set fact_kind.
	MetricFactsEmittedTotal = MetricsPrefix + "facts_emitted_total"
	// MetricWarningsTotal counts emitted warning facts by closed-set
	// warning_kind and reason.
	MetricWarningsTotal = MetricsPrefix + "warnings_total"
	// MetricAPICallsTotal counts Kubernetes API calls by closed-set operation
	// and outcome.
	MetricAPICallsTotal = MetricsPrefix + "api_calls_total"
	// MetricSnapshotDurationSeconds records per-claim snapshot duration in
	// seconds with explicit bucket boundaries (0.01..300s).
	MetricSnapshotDurationSeconds = MetricsPrefix + "snapshot_duration_seconds"
)

const (
	claimModeLive    = "live"
	claimModeReplay  = "replay"
	claimModeUnknown = "unknown"

	claimOutcomeCanceled = "canceled"
	failureClassNone     = "none"
	failureClassCanceled = "canceled"
	labelValueOther      = "other"

	apiOutcomeOK    = "ok"
	apiOutcomeError = "error"
)

// snapshotDurationBuckets defines explicit second boundaries (0.01s..300s) for
// MetricSnapshotDurationSeconds so Result.Telemetry always carries explicit
// histogram bounds rather than OTEL SDK defaults.
var snapshotDurationBuckets = []float64{
	0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300,
}

// SnapshotDurationBuckets returns a copy of the explicit histogram bucket
// boundaries (in seconds) configured on MetricSnapshotDurationSeconds.
func SnapshotDurationBuckets() []float64 {
	return slices.Clone(snapshotDurationBuckets)
}

// NewBootstrapConfig returns the canonical eshu-sdk/otel CollectorConfig for
// one --sdk-stdio process invocation. Logs always write to stderr (never
// stdout, which carries the collector wire protocol).
func NewBootstrapConfig(stderr io.Writer) eshuotel.CollectorConfig {
	return eshuotel.CollectorConfig{
		ServiceName:      ServiceName,
		ServiceNamespace: telemetrycontract.DefaultServiceNamespace,
		ServiceVersion:   ComponentVersion(),
		Component:        CollectorKind,
		RuntimeRole:      "collector",
		LogWriter:        stderr,
	}
}

var allowedFactKinds = func() map[string]struct{} {
	kinds := FactKinds()
	out := make(map[string]struct{}, len(kinds))
	for _, kind := range kinds {
		out[kind] = struct{}{}
	}
	return out
}()

// claimMetrics holds the OTEL metric instruments for one Handler invocation.
// All label values pass through explicit closed-set allowlists so cluster
// names, namespaces, pod names, resource names, URLs, and secrets can never
// enter a metric series.
type claimMetrics struct {
	claimsTotal      metric.Int64Counter
	factsEmitted     metric.Int64Counter
	warningsTotal    metric.Int64Counter
	apiCallsTotal    metric.Int64Counter
	snapshotDuration metric.Float64Histogram
}

func newClaimMetrics(meter metric.Meter) *claimMetrics {
	if meter == nil {
		return nil
	}
	claimsTotal, err := meter.Int64Counter(
		MetricClaimsTotal,
		metric.WithDescription("Total Kubernetes live collector claims handled."),
		metric.WithUnit("{claim}"),
	)
	if err != nil {
		return nil
	}
	factsEmitted, err := meter.Int64Counter(
		MetricFactsEmittedTotal,
		metric.WithDescription("Total facts emitted in collector results by fact kind."),
		metric.WithUnit("{fact}"),
	)
	if err != nil {
		return nil
	}
	warningsTotal, err := meter.Int64Counter(
		MetricWarningsTotal,
		metric.WithDescription("Total warning facts emitted in collector results by warning kind and reason."),
		metric.WithUnit("{warning}"),
	)
	if err != nil {
		return nil
	}
	apiCallsTotal, err := meter.Int64Counter(
		MetricAPICallsTotal,
		metric.WithDescription("Total Kubernetes API calls issued during snapshot collection."),
		metric.WithUnit("{call}"),
	)
	if err != nil {
		return nil
	}
	snapshotDuration, err := meter.Float64Histogram(
		MetricSnapshotDurationSeconds,
		metric.WithDescription("Wall-clock duration of one Kubernetes live collector claim in seconds."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(snapshotDurationBuckets...),
	)
	if err != nil {
		return nil
	}
	return &claimMetrics{
		claimsTotal:      claimsTotal,
		factsEmitted:     factsEmitted,
		warningsTotal:    warningsTotal,
		apiCallsTotal:    apiCallsTotal,
		snapshotDuration: snapshotDuration,
	}
}

func (m *claimMetrics) recordClaim(ctx context.Context, mode, outcome, failureClass string, duration time.Duration) {
	if m == nil {
		return
	}
	recordCtx := context.WithoutCancel(ctx)
	safeMode := allowClaimMode(mode)
	safeOutcome := allowClaimOutcome(outcome)
	safeFailure := allowFailureClass(failureClass)
	m.claimsTotal.Add(recordCtx, 1, metric.WithAttributes(
		attribute.String("mode", safeMode),
		attribute.String("outcome", safeOutcome),
		attribute.String("failure_class", safeFailure),
	))
	secs := duration.Seconds()
	if secs < 0 {
		secs = 0
	}
	m.snapshotDuration.Record(recordCtx, secs, metric.WithAttributes(
		attribute.String("mode", safeMode),
		attribute.String("outcome", safeOutcome),
	))
}

func (m *claimMetrics) recordFacts(ctx context.Context, facts []sdk.Fact) {
	if m == nil || len(facts) == 0 {
		return
	}
	recordCtx := context.WithoutCancel(ctx)
	kindCounts := make(map[string]int64)
	type warningKey struct {
		kind   string
		reason string
	}
	warningCounts := make(map[warningKey]int64)
	for _, fact := range facts {
		kindCounts[allowFactKind(fact.Kind)]++
		if fact.Kind == FactKindWarning || fact.Kind == FactKindSecretsIAMCoverageWarning {
			warningCounts[warningKey{
				kind:   allowWarningKind(fact.Kind),
				reason: allowWarningReason(warningReasonFromFact(fact)),
			}]++
		}
	}
	for kind, count := range kindCounts {
		m.factsEmitted.Add(recordCtx, count, metric.WithAttributes(
			attribute.String("fact_kind", kind),
		))
	}
	for key, count := range warningCounts {
		m.warningsTotal.Add(recordCtx, count, metric.WithAttributes(
			attribute.String("warning_kind", key.kind),
			attribute.String("reason", key.reason),
		))
	}
}

func (m *claimMetrics) recordAPICall(ctx context.Context, operation string, err error) {
	if m == nil {
		return
	}
	recordCtx := context.WithoutCancel(ctx)
	outcome := apiOutcomeOK
	if err != nil {
		outcome = apiOutcomeError
	}
	m.apiCallsTotal.Add(recordCtx, 1, metric.WithAttributes(
		attribute.String("operation", allowAPIOperation(operation)),
		attribute.String("outcome", outcome),
	))
}

func warningReasonFromFact(fact sdk.Fact) string {
	if fact.Payload == nil {
		return ""
	}
	switch fact.Kind {
	case FactKindWarning:
		if reason, ok := fact.Payload["reason"].(string); ok {
			return reason
		}
	case FactKindSecretsIAMCoverageWarning:
		if reason, ok := fact.Payload["warning_kind"].(string); ok {
			return reason
		}
	}
	return ""
}

func resultFailureClass(result sdk.Result) string {
	for _, status := range result.Statuses {
		if status.Class == sdk.StatusFailure && strings.TrimSpace(status.FailureClass) != "" {
			return status.FailureClass
		}
	}
	return failureClassNone
}

func allowClaimMode(mode string) string {
	switch mode {
	case claimModeLive, claimModeReplay:
		return mode
	default:
		return claimModeUnknown
	}
}

func allowClaimOutcome(outcome string) string {
	switch outcome {
	case string(sdk.ResultComplete),
		string(sdk.ResultPartial),
		string(sdk.ResultUnchanged),
		string(sdk.ResultRetryable),
		string(sdk.ResultTerminal),
		claimOutcomeCanceled:
		return outcome
	default:
		return labelValueOther
	}
}

func allowFailureClass(class string) string {
	switch class {
	case "", failureClassNone:
		return failureClassNone
	case FailureInvalidConfig,
		FailureClaimDeadline,
		FailureRecordBudget,
		FailurePayloadBudget,
		FailureResultBudget,
		FailureCollection,
		failureClassCanceled:
		return class
	default:
		return labelValueOther
	}
}

func allowFactKind(kind string) string {
	if _, ok := allowedFactKinds[kind]; ok {
		return kind
	}
	return labelValueOther
}

func allowWarningKind(kind string) string {
	switch kind {
	case FactKindWarning, FactKindSecretsIAMCoverageWarning:
		return kind
	default:
		return labelValueOther
	}
}

func allowWarningReason(reason string) string {
	switch strings.TrimSpace(reason) {
	case kuberneteslive.WarningForbiddenResource,
		kuberneteslive.WarningResourceUnavailable,
		kuberneteslive.WarningDiscoveryFailed,
		kuberneteslive.WarningPartialList,
		kuberneteslive.WarningInvalidOwnerReference,
		kuberneteslive.WarningSelectorAmbiguous:
		return strings.TrimSpace(reason)
	default:
		return labelValueOther
	}
}

func allowAPIOperation(op string) string {
	switch op {
	case "ping",
		"list_" + kuberneteslive.ResourceScopeNamespaces,
		"list_" + kuberneteslive.ResourceScopeServices,
		"list_" + kuberneteslive.ResourceScopeServiceAccounts,
		"list_" + kuberneteslive.ResourceScopeRoles,
		"list_" + kuberneteslive.ResourceScopeClusterRoles,
		"list_" + kuberneteslive.ResourceScopeRoleBindings,
		"list_" + kuberneteslive.ResourceScopeClusterRoleBindings,
		"list_" + kuberneteslive.ResourceScopeDeployments,
		"list_" + kuberneteslive.ResourceScopeReplicaSets,
		"list_" + kuberneteslive.ResourceScopeStatefulSets,
		"list_" + kuberneteslive.ResourceScopeDaemonSets,
		"list_" + kuberneteslive.ResourceScopeCronJobs,
		"list_" + kuberneteslive.ResourceScopeJobs,
		"list_" + kuberneteslive.ResourceScopePods,
		"list_" + kuberneteslive.ResourceScopeIngresses,
		"list_" + kuberneteslive.ResourceScopeNodes,
		"list_" + kuberneteslive.ResourceScopePersistentVolumes,
		"list_" + kuberneteslive.ResourceScopePersistentVolumeClaims,
		"list_" + kuberneteslive.ResourceScopeConfigMaps,
		"list_" + kuberneteslive.ResourceScopeNetworkPolicies,
		"list_" + kuberneteslive.ResourceScopeHorizontalPodAutoscalers,
		"list_" + kuberneteslive.ResourceScopePodDisruptionBudgets,
		"list_optional_resources":
		return op
	default:
		return labelValueOther
	}
}
