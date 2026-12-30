// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
)

// TestCursorFirstClaimAdvancesToSnapshotDigest proves a claim with no host
// cursor emits the full snapshot and advances the cursor to its canonical
// FreshnessHint with the three guard fields and nothing else.
func TestCursorFirstClaimAdvancesToSnapshotDigest(t *testing.T) {
	t.Parallel()

	run := serveCursorClaim(t, newCursorClient(cursorDeployment("web", "img:1")), cursorBaseTime, handlerTargetConfig())
	if run.result.State != sdk.ResultComplete || len(run.result.Facts) == 0 {
		t.Fatalf("State = %q facts = %d, want complete with facts", run.result.State, len(run.result.Facts))
	}
	assertValidResult(t, run.result)
	assertDecisions(t, run, "miss")
	hint := run.result.Generation.FreshnessHint
	if !strings.HasPrefix(hint, "complete:") {
		t.Fatalf("FreshnessHint = %q, want complete:<sha256>", hint)
	}
	cursor := run.wireCursor(t)
	if cursor["cursor_value"] != hint {
		t.Fatalf("cursor_value = %v, want the FreshnessHint %q", cursor["cursor_value"], hint)
	}
	meta, _ := cursor["metadata"].(map[string]any)
	if len(meta) != 3 {
		t.Fatalf("metadata = %v, want exactly the three guard fields", meta)
	}
	if meta[scopecursor.MetaDigestVersion] != cursorDigestVersion {
		t.Fatalf("digest_version = %v, want %q", meta[scopecursor.MetaDigestVersion], cursorDigestVersion)
	}
	if fp, _ := meta[scopecursor.MetaConfigFingerprint].(string); len(fp) != 64 {
		t.Fatalf("config_fingerprint = %q, want 64-hex sha256", fp)
	}
	if meta[scopecursor.MetaFullAt] != cursorBaseTime.Format(time.RFC3339) {
		t.Fatalf("full_at = %v, want %s", meta[scopecursor.MetaFullAt], cursorBaseTime.Format(time.RFC3339))
	}
	if _, ok := cursor["hold"]; ok {
		t.Fatalf("clean complete carried hold: %v", cursor)
	}
	for _, leak := range []string{"https://", "kubernetes.default.svc", "token"} {
		if strings.Contains(strings.ToLower(stringify(cursor)), leak) {
			t.Fatalf("cursor carries %q: %v", leak, cursor)
		}
	}
}

// TestCursorSecondClaimReportsUnchanged proves the round trip: the cursor the
// first claim emitted, injected by the host on the next claim over the same
// cluster state, yields unchanged with zero facts and the cursor preserved
// (full_at kept from the full emission, not bumped).
func TestCursorSecondClaimReportsUnchanged(t *testing.T) {
	t.Parallel()

	client := newCursorClient(cursorDeployment("web", "img:1"))
	first := serveCursorClaim(t, client, cursorBaseTime, handlerTargetConfig())
	later := cursorBaseTime.Add(time.Hour)
	host := hostCursorFromWire(t, first.wireCursor(t), cursorBaseTime)
	second := serveCursorClaim(t, client, later, withHostCursor(handlerTargetConfig(), host))

	if second.result.State != sdk.ResultUnchanged {
		t.Fatalf("State = %q, want unchanged", second.result.State)
	}
	if len(second.result.Facts) != 0 {
		t.Fatalf("Facts = %d, want 0 on unchanged", len(second.result.Facts))
	}
	want := []sdk.Status{{Class: sdk.StatusProgress, FactCount: 0}}
	if len(second.result.Statuses) != 1 || second.result.Statuses[0] != want[0] {
		t.Fatalf("Statuses = %+v, want %+v", second.result.Statuses, want)
	}
	if second.result.Generation.FreshnessHint != first.result.Generation.FreshnessHint {
		t.Fatalf("FreshnessHint = %q, want %q", second.result.Generation.FreshnessHint, first.result.Generation.FreshnessHint)
	}
	if second.result.Generation.ID != handlerClaim().GenerationID {
		t.Fatalf("Generation.ID = %q, want the claim generation", second.result.Generation.ID)
	}
	assertValidResult(t, second.result)
	assertDecisions(t, second, "unchanged")
	cursor := second.wireCursor(t)
	if cursor["cursor_value"] != first.result.Generation.FreshnessHint {
		t.Fatalf("cursor_value = %v, want preserved digest", cursor["cursor_value"])
	}
	firstMeta := first.wireCursor(t)["metadata"].(map[string]any)
	secondMeta := cursor["metadata"].(map[string]any)
	if stringify(firstMeta) != stringify(secondMeta) {
		t.Fatalf("metadata = %v, want preserved %v (full_at must not move on unchanged)", secondMeta, firstMeta)
	}
}

// TestCursorWorkloadChangeForcesFullEmit proves any workload added, modified,
// or deleted between claims changes the digest and forces a full complete
// emission that advances the cursor.
func TestCursorWorkloadChangeForcesFullEmit(t *testing.T) {
	t.Parallel()

	base := []kuberneteslive.WorkloadObject{cursorDeployment("web", "img:1"), cursorDeployment("api", "img:1")}
	cases := map[string][]kuberneteslive.WorkloadObject{
		"added":    append(append([]kuberneteslive.WorkloadObject(nil), base...), cursorDeployment("worker", "img:1")),
		"modified": {cursorDeployment("web", "img:2"), cursorDeployment("api", "img:1")},
		"deleted":  {cursorDeployment("web", "img:1")},
	}
	for name, next := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first := serveCursorClaim(t, newCursorClient(base...), cursorBaseTime, handlerTargetConfig())
			host := hostCursorFromWire(t, first.wireCursor(t), cursorBaseTime)
			second := serveCursorClaim(t, newCursorClient(next...), cursorBaseTime.Add(time.Hour),
				withHostCursor(handlerTargetConfig(), host))

			if second.result.State != sdk.ResultComplete || len(second.result.Facts) == 0 {
				t.Fatalf("State = %q facts = %d, want full complete", second.result.State, len(second.result.Facts))
			}
			assertDecisions(t, second, "advanced")
			hint := second.result.Generation.FreshnessHint
			if hint == first.result.Generation.FreshnessHint {
				t.Fatalf("digest did not change after workload %s", name)
			}
			cursor := second.wireCursor(t)
			if cursor["cursor_value"] != hint {
				t.Fatalf("cursor_value = %v, want new digest %q", cursor["cursor_value"], hint)
			}
			meta := cursor["metadata"].(map[string]any)
			if meta[scopecursor.MetaFullAt] != cursorBaseTime.Add(time.Hour).Format(time.RFC3339) {
				t.Fatalf("full_at = %v, want the new full emission time", meta[scopecursor.MetaFullAt])
			}
		})
	}
}

// TestCursorGuardAndBackstopForceFullEmit proves an equal digest still emits
// in full when the config fingerprint or digest version differs, or when the
// last full emission is at least 24h old; just under 24h stays unchanged.
func TestCursorGuardAndBackstopForceFullEmit(t *testing.T) {
	t.Parallel()

	client := newCursorClient(cursorDeployment("web", "img:1"))
	first := serveCursorClaim(t, client, cursorBaseTime, handlerTargetConfig())
	digest := first.result.Generation.FreshnessHint
	fingerprint := first.wireCursor(t)["metadata"].(map[string]any)[scopecursor.MetaConfigFingerprint].(string)
	now := cursorBaseTime.Add(48 * time.Hour)

	changedConfig := handlerTargetConfig()
	changedConfig["environment"] = "staging"

	cases := []struct {
		name         string
		config       map[string]any
		cursor       map[string]any
		wantState    sdk.ResultState
		wantDecision string
	}{
		{
			"fingerprint mismatch", handlerTargetConfig(),
			guardedCursor(digest, strings.Repeat("0", 64), cursorDigestVersion, now.Add(-time.Hour)),
			sdk.ResultComplete, "miss:other",
		},
		{
			"config changed", changedConfig,
			guardedCursor(digest, fingerprint, cursorDigestVersion, now.Add(-time.Hour)),
			sdk.ResultComplete, "miss:other",
		},
		{
			"digest version mismatch", handlerTargetConfig(),
			guardedCursor(digest, fingerprint, "k8s-live-cursor-v0", now.Add(-time.Hour)),
			sdk.ResultComplete, "miss:other",
		},
		{
			"backstop exactly 24h", handlerTargetConfig(),
			guardedCursor(digest, fingerprint, cursorDigestVersion, now.Add(-24*time.Hour)),
			sdk.ResultComplete, "backstop_forced",
		},
		{
			"backstop missing full_at", handlerTargetConfig(),
			map[string]any{"cursor_value": digest, "metadata": map[string]any{
				scopecursor.MetaConfigFingerprint: fingerprint, scopecursor.MetaDigestVersion: cursorDigestVersion,
			}},
			sdk.ResultComplete, "backstop_forced",
		},
		{
			"just under 24h", handlerTargetConfig(),
			guardedCursor(digest, fingerprint, cursorDigestVersion, now.Add(-24*time.Hour+time.Minute)),
			sdk.ResultUnchanged, "unchanged",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			run := serveCursorClaim(t, client, now, withHostCursor(tc.config, tc.cursor))
			if run.result.State != tc.wantState {
				t.Fatalf("State = %q, want %q", run.result.State, tc.wantState)
			}
			assertDecisions(t, run, tc.wantDecision)
			assertValidResult(t, run.result)
			if tc.wantState != sdk.ResultComplete {
				return
			}
			if len(run.result.Facts) == 0 {
				t.Fatal("full emit carried no facts")
			}
			meta := run.wireCursor(t)["metadata"].(map[string]any)
			if meta[scopecursor.MetaFullAt] != now.Format(time.RFC3339) {
				t.Fatalf("full_at = %v, want refreshed to %s", meta[scopecursor.MetaFullAt], now.Format(time.RFC3339))
			}
			if meta[scopecursor.MetaDigestVersion] != cursorDigestVersion {
				t.Fatalf("digest_version = %v, want %q", meta[scopecursor.MetaDigestVersion], cursorDigestVersion)
			}
		})
	}
}

// TestCursorDegradedScanAdvancesToUnconfirmedSentinel proves a partial
// snapshot and a complete snapshot carrying warning facts both keep every fact
// and emit the bare unconfirmed sentinel advance (never hold:true and never
// unchanged), even when the stored cursor matches the degraded digest or holds
// a prior sentinel.
func TestCursorDegradedScanAdvancesToUnconfirmedSentinel(t *testing.T) {
	t.Parallel()

	partial := newCursorClient(cursorDeployment("web", "img:1"))
	partial.servicesPartial = true
	warned := newCursorClient(cursorDeployment("web", "img:1"))
	warned.ingresses = []kuberneteslive.IngressObject{{
		Meta: kuberneteslive.ObjectMeta{
			APIGroup: "networking.k8s.io", Version: "v1", Resource: "ingresses",
			Namespace: "default", Name: "edge", UID: "uid-edge",
		},
		BackendServices: []string{"missing-svc"},
	}}
	cases := map[string]struct {
		client    *cursorClient
		wantState sdk.ResultState
	}{
		"partial":                    {partial, sdk.ResultPartial},
		"complete with warning fact": {warned, sdk.ResultComplete},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			first := serveCursorClaim(t, tc.client, cursorBaseTime, handlerTargetConfig())
			if first.result.State != tc.wantState {
				t.Fatalf("State = %q, want %q", first.result.State, tc.wantState)
			}
			assertDecisions(t, first, "advanced:other")
			assertUnconfirmedSentinel(t, first)

			// A guard-matching cursor equal to the degraded digest must still
			// commit in full and emit the unconfirmed sentinel.
			fingerprint := liveConfigFingerprint(handlerClaim(), mustTarget(t), ResourceUse{}.withDefaults())
			matching := guardedCursor(first.result.Generation.FreshnessHint, fingerprint, cursorDigestVersion, cursorBaseTime)
			second := serveCursorClaim(t, tc.client, cursorBaseTime.Add(time.Hour), withHostCursor(handlerTargetConfig(), matching))
			if second.result.State != tc.wantState || len(second.result.Facts) == 0 {
				t.Fatalf("State = %q facts = %d, want %q with every fact kept", second.result.State, len(second.result.Facts), tc.wantState)
			}
			assertDecisions(t, second, "advanced:other")
			assertUnconfirmedSentinel(t, second)

			// A stored unconfirmed sentinel (persisted bare or even with
			// guard metadata) must never match a subsequent degraded claim as
			// unchanged.
			storedSentinel := applyWireCursorToHost(t, matching, second.wireCursor(t), cursorBaseTime.Add(time.Hour))
			third := serveCursorClaim(t, tc.client, cursorBaseTime.Add(2*time.Hour), withHostCursor(handlerTargetConfig(), storedSentinel))
			if third.result.State != tc.wantState || len(third.result.Facts) == 0 {
				t.Fatalf("State = %q facts = %d, want %q with every fact kept", third.result.State, len(third.result.Facts), tc.wantState)
			}
			assertDecisions(t, third, "advanced:other")
			assertUnconfirmedSentinel(t, third)
		})
	}
}

// TestCursorCleanDegradedCleanRecoveryDoesNotStrandGraph is the regression
// proof for the stale-cursor sentinel ruling: in core Eshu both ResultPartial
// and degraded ResultComplete overwrite ingestion_scopes.active_generation_id.
// When Claim 1 (clean A) advances to digest(A), Claim 2 (degraded/partial B)
// must advance the cursor to kubernetes-live-unconfirmed (not hold:true) and
// must not copy digest(A) into generation.freshness_hint, so Claim 3 (clean A
// recovered) commits A in full instead of returning ResultUnchanged and
// stranding the graph on B.
func TestCursorCleanDegradedCleanRecoveryDoesNotStrandGraph(t *testing.T) {
	t.Parallel()

	cleanA := newCursorClient(cursorDeployment("web", "img:1"))
	partialB := newCursorClient(cursorDeployment("web", "img:1"))
	partialB.servicesPartial = true
	warnedB := newCursorClient(cursorDeployment("web", "img:1"))
	warnedB.ingresses = []kuberneteslive.IngressObject{{
		Meta: kuberneteslive.ObjectMeta{
			APIGroup: "networking.k8s.io", Version: "v1", Resource: "ingresses",
			Namespace: "default", Name: "edge", UID: "uid-edge",
		},
		BackendServices: []string{"missing-svc"},
	}}
	cases := map[string]struct {
		degraded  *cursorClient
		wantState sdk.ResultState
	}{
		"partial":                    {partialB, sdk.ResultPartial},
		"complete with warning fact": {warnedB, sdk.ResultComplete},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			t1 := cursorBaseTime
			t2 := t1.Add(time.Hour)
			t3 := t2.Add(time.Hour)
			t4 := t3.Add(time.Hour)

			// Claim 1: clean A commits in full and stores digest(A).
			claim1 := serveCursorClaim(t, cleanA, t1, handlerTargetConfig())
			if claim1.result.State != sdk.ResultComplete || len(claim1.result.Facts) == 0 {
				t.Fatalf("claim1 State = %q facts = %d, want clean complete", claim1.result.State, len(claim1.result.Facts))
			}
			digestA := claim1.result.Generation.FreshnessHint
			stored1 := applyWireCursorToHost(t, nil, claim1.wireCursor(t), t1)

			// Claim 2: degraded/partial B commits, does NOT copy stale clean
			// hint into generation.freshness_hint, and overwrites the stored
			// cursor with kubernetes-live-unconfirmed.
			claim2 := serveCursorClaim(t, tc.degraded, t2, withHostCursor(handlerTargetConfig(), stored1))
			if claim2.result.State != tc.wantState || len(claim2.result.Facts) == 0 {
				t.Fatalf("claim2 State = %q facts = %d, want %q with facts", claim2.result.State, len(claim2.result.Facts), tc.wantState)
			}
			if claim2.result.Generation.FreshnessHint == digestA {
				t.Fatalf("claim2 copied stale clean hint %q into generation.freshness_hint", digestA)
			}
			assertValidResult(t, claim2.result)
			stored2 := applyWireCursorToHost(t, stored1, claim2.wireCursor(t), t2)

			// Claim 3: cluster recovers to clean A; must commit A in full and
			// must NOT return unchanged. Checked before Claim 2's wire details
			// so reverting to Hold() fails directly on the stranded-graph bug.
			claim3 := serveCursorClaim(t, cleanA, t3, withHostCursor(handlerTargetConfig(), stored2))
			if claim3.result.State != sdk.ResultComplete {
				t.Fatalf("claim3 State = %q, want complete (must not strand graph on degraded B via unchanged)", claim3.result.State)
			}
			assertDecisions(t, claim2, "advanced:other")
			assertUnconfirmedSentinel(t, claim2)
			if len(claim3.result.Facts) != len(claim1.result.Facts) {
				t.Fatalf("claim3 facts = %d, want full snapshot %d", len(claim3.result.Facts), len(claim1.result.Facts))
			}
			if claim3.result.Generation.FreshnessHint != digestA {
				t.Fatalf("claim3 FreshnessHint = %q, want %q", claim3.result.Generation.FreshnessHint, digestA)
			}
			assertValidResult(t, claim3.result)
			assertDecisions(t, claim3, "miss:other")
			cursor3 := claim3.wireCursor(t)
			if cursor3["cursor_value"] != digestA {
				t.Fatalf("claim3 cursor_value = %v, want restored %q", cursor3["cursor_value"], digestA)
			}
			meta3 := cursor3["metadata"].(map[string]any)
			if meta3[scopecursor.MetaFullAt] != t3.Format(time.RFC3339) {
				t.Fatalf("claim3 full_at = %v, want %s", meta3[scopecursor.MetaFullAt], t3.Format(time.RFC3339))
			}

			// Claim 4: once clean A is committed again, the next clean A may
			// safely report unchanged.
			stored3 := applyWireCursorToHost(t, stored2, cursor3, t3)
			claim4 := serveCursorClaim(t, cleanA, t4, withHostCursor(handlerTargetConfig(), stored3))
			if claim4.result.State != sdk.ResultUnchanged || len(claim4.result.Facts) != 0 {
				t.Fatalf("claim4 State = %q facts = %d, want unchanged with 0 facts", claim4.result.State, len(claim4.result.Facts))
			}
			assertDecisions(t, claim4, "unchanged")
		})
	}
}

// TestCursorStoredSentinelNeverMatchesUnchanged proves a stored unconfirmed
// sentinel can never match any subsequent claim as unchanged — even if guard
// metadata and a fresh full_at were somehow present alongside it.
func TestCursorStoredSentinelNeverMatchesUnchanged(t *testing.T) {
	t.Parallel()

	client := newCursorClient(cursorDeployment("web", "img:1"))
	fingerprint := liveConfigFingerprint(handlerClaim(), mustTarget(t), ResourceUse{}.withDefaults())
	craftedSentinel := guardedCursor(cursorUnconfirmedSentinel, fingerprint, cursorDigestVersion, cursorBaseTime)

	clean := serveCursorClaim(t, client, cursorBaseTime.Add(time.Hour), withHostCursor(handlerTargetConfig(), craftedSentinel))
	if clean.result.State != sdk.ResultComplete || len(clean.result.Facts) == 0 {
		t.Fatalf("clean State = %q facts = %d, want full complete", clean.result.State, len(clean.result.Facts))
	}
	assertDecisions(t, clean, "miss:other")
	if clean.wireCursor(t)["cursor_value"] != clean.result.Generation.FreshnessHint {
		t.Fatalf("clean cursor_value = %v, want clean digest %q", clean.wireCursor(t)["cursor_value"], clean.result.Generation.FreshnessHint)
	}
}

func mustTarget(t *testing.T) kuberneteslive.ClusterTarget {
	t.Helper()
	target, _, err := resolveTarget(handlerTargetConfig(), handlerClaim().Scope.ID)
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	return target
}

func stringify(v any) string {
	encoded, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func assertCanonicalLogFields(t *testing.T, rec map[string]any, wantTraceID string, requireSpanAndInfo bool) {
	t.Helper()
	if rec["service_name"] != ServiceName ||
		rec["component"] != CollectorKind ||
		rec["runtime_role"] != "collector" ||
		rec["trace_id"] != wantTraceID {
		t.Fatalf("canonical log missing fields: %v", rec)
	}
	if requireSpanAndInfo {
		if rec["severity_text"] != "INFO" {
			t.Fatalf("canonical scope_cursor log severity_text = %v, want INFO (%v)", rec["severity_text"], rec)
		}
		if spanID, _ := rec["span_id"].(string); spanID == "" {
			t.Fatalf("canonical scope_cursor log missing span_id: %v", rec)
		}
	}
}

// TestHandlerCursorLoggerRoutesExclusivelyToLogger proves Handler.cursorLogger
// prefers h.Logger over the h.Log fallback for every scope_cursor record,
// including DecisionIgnoredInvalid on malformed host_scope_cursor input.
func TestHandlerCursorLoggerRoutesExclusivelyToLogger(t *testing.T) {
	t.Parallel()

	var loggerBuf, logBuf bytes.Buffer
	tc := &sdk.TraceContext{Traceparent: testTraceparent}
	tracedCtx, rt, _ := newIsolatedRuntime(t, &loggerBuf, tc)
	defer func() { _ = rt.Shutdown(context.WithoutCancel(tracedCtx)) }()

	handler := Handler{
		Now: func() time.Time { return cursorBaseTime },
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return newCursorClient(cursorDeployment("web", "img:1")), nil
		}),
		Log:    &logBuf,
		Logger: rt.Logger,
	}
	cfg := withHostCursor(handlerTargetConfig(), "not-an-object")
	if _, _, err := handler.HandleWithCursor(tracedCtx, Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           handlerClaim(),
		Contract:        Contract(),
		Config:          cfg,
		TraceContext:    tc,
	}); err != nil {
		t.Fatalf("HandleWithCursor() error = %v", err)
	}

	var got []string
	for _, line := range strings.Split(strings.TrimSpace(loggerBuf.String()), "\n") {
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("logger line %q is not valid JSON: %v", line, err)
		}
		if rec["event"] != "scope_cursor" {
			continue
		}
		assertCanonicalLogFields(t, rec, testTraceID, true)
		entry, _ := rec["cursor_decision"].(string)
		if reason, _ := rec["reason"].(string); reason != "" {
			entry += ":" + reason
		}
		got = append(got, entry)
	}
	want := "ignored_invalid:" + scopecursor.InvalidReasonNotObject + ",miss"
	if strings.Join(got, ",") != want {
		t.Fatalf("Logger scope_cursor decisions = %q, want %q\nloggerBuf:\n%s", strings.Join(got, ","), want, loggerBuf.String())
	}
	if strings.Contains(logBuf.String(), `"scope_cursor"`) {
		t.Fatalf("Log fallback buffer unexpectedly received scope_cursor record:\n%s", logBuf.String())
	}
}
