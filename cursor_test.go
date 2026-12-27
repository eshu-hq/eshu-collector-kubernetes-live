// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/internal/scopecursor"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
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
			sdk.ResultComplete, "miss:guard_mismatch",
		},
		{
			"config changed", changedConfig,
			guardedCursor(digest, fingerprint, cursorDigestVersion, now.Add(-time.Hour)),
			sdk.ResultComplete, "miss:guard_mismatch",
		},
		{
			"digest version mismatch", handlerTargetConfig(),
			guardedCursor(digest, fingerprint, "k8s-live-cursor-v0", now.Add(-time.Hour)),
			sdk.ResultComplete, "miss:guard_mismatch",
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

// TestCursorDegradedScanHolds proves a partial snapshot and a complete
// snapshot carrying warning facts both emit an explicit hold, even when the
// host cursor would otherwise match, so a degraded scan never confirms or
// advances the cursor.
func TestCursorDegradedScanHolds(t *testing.T) {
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
			assertDecisions(t, first, "held")
			assertHold(t, first)

			// A guard-matching cursor equal to the degraded digest must still
			// hold: the snapshot is not full evidence.
			fingerprint := liveConfigFingerprint(handlerClaim(), mustTarget(t), ResourceUse{}.withDefaults())
			matching := guardedCursor(first.result.Generation.FreshnessHint, fingerprint, cursorDigestVersion, cursorBaseTime)
			second := serveCursorClaim(t, tc.client, cursorBaseTime.Add(time.Hour), withHostCursor(handlerTargetConfig(), matching))
			if second.result.State != tc.wantState || len(second.result.Facts) == 0 {
				t.Fatalf("State = %q facts = %d, want %q with every fact kept", second.result.State, len(second.result.Facts), tc.wantState)
			}
			assertDecisions(t, second, "held")
			assertHold(t, second)
		})
	}
}

func assertHold(t *testing.T, run cursorRun) {
	t.Helper()
	cursor := run.wireCursor(t)
	if len(cursor) != 1 || cursor["hold"] != true {
		t.Fatalf("cursor = %v, want exactly {\"hold\":true}", cursor)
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
