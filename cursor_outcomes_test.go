// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
)

// TestCursorNeverRidesAFailure proves retryable and terminal results carry no
// cursor object and log no cursor decision, even when the host injected a
// valid cursor, so a failed claim never moves or confirms the stored cursor.
func TestCursorNeverRidesAFailure(t *testing.T) {
	t.Parallel()

	injected := guardedCursor("complete:"+strings.Repeat("a", 64), strings.Repeat("b", 64), cursorDigestVersion, cursorBaseTime)
	pingFails := newCursorClient()
	pingFails.pingErr = errors.New("connection refused")
	tooSmall := handlerTargetConfig()
	tooSmall["limits"] = map[string]any{"max_records_per_claim": 1}

	cases := []struct {
		name      string
		handler   Handler
		config    map[string]any
		wantState sdk.ResultState
	}{
		{"retryable ping failure", handlerWith(pingFails), handlerTargetConfig(), sdk.ResultRetryable},
		{"terminal no backend", Handler{}, handlerTargetConfig(), sdk.ResultTerminal},
		{"terminal invalid config", handlerWith(newCursorClient()), map[string]any{"cluster_id": "ops-qa-1"}, sdk.ResultTerminal},
		{"terminal record budget", handlerWith(newCursorClient(cursorDeployment("web", "img:1"))), tooSmall, sdk.ResultTerminal},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			handler := tc.handler
			handler.Now = func() time.Time { return cursorBaseTime }
			claim := handlerClaim()
			claim.Deadline = time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
			run := serveWith(t, handler, claim, withHostCursor(tc.config, injected))
			if run.result.State != tc.wantState {
				t.Fatalf("State = %q, want %q; statuses = %+v", run.result.State, tc.wantState, run.result.Statuses)
			}
			if run.update != nil {
				t.Fatalf("update = %+v, want nil on %s", run.update, tc.wantState)
			}
			if strings.Contains(run.stdout, `"cursor"`) {
				t.Fatalf("stdout carries a cursor on %s: %s", tc.wantState, run.stdout)
			}
			assertDecisions(t, run)
		})
	}
}

// TestCursorRefusedOnFailureAtEncode proves the stdio encoder is the last
// guard: a cursor paired with a retryable or terminal result is refused
// before any byte reaches stdout.
func TestCursorRefusedOnFailureAtEncode(t *testing.T) {
	t.Parallel()

	updates := []*scopecursor.Update{
		scopecursor.Hold(),
		{CursorValue: cursorUnconfirmedSentinel},
	}
	for _, state := range []sdk.ResultState{sdk.ResultRetryable, sdk.ResultTerminal} {
		for _, update := range updates {
			var stdout bytes.Buffer
			err := scopecursor.Encode(&stdout, sdk.Result{State: state}, update)
			if err == nil || stdout.Len() != 0 {
				t.Fatalf("Encode(%s, %+v) err = %v stdout = %q, want refusal and no bytes", state, update, err, stdout.String())
			}
		}
	}
}

// TestCursorRequiresCleanDigest proves a complete result whose hint is empty
// or not a full-coverage digest advances to the bare unconfirmed sentinel
// instead of matching unchanged or copying a stale clean hint.
func TestCursorRequiresCleanDigest(t *testing.T) {
	t.Parallel()

	staleClean := "complete:" + strings.Repeat("9", 64)
	fp := strings.Repeat("f", 64)
	plan := cursorPlan{
		fingerprint: fp,
		cursor: hostCursor{
			found: true,
			state: scopecursor.State{
				CursorValue: staleClean,
				Metadata:    scopecursor.NewMetadata(fp, cursorDigestVersion, cursorBaseTime, nil),
			},
		},
	}
	for _, hint := range []string{"", "partial:" + strings.Repeat("a", 64), "unchanged-digest", cursorUnconfirmedSentinel} {
		var log bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&log, nil))
		result := sdk.Result{State: sdk.ResultComplete, Generation: sdk.Generation{FreshnessHint: hint}}
		out, update := applyHostCursor(context.Background(), result, plan, cursorBaseTime.Add(time.Hour), logger)
		if out.State != sdk.ResultComplete {
			t.Fatalf("hint %q: State = %q, want complete (never unchanged)", hint, out.State)
		}
		if out.Generation.FreshnessHint != hint || out.Generation.FreshnessHint == staleClean {
			t.Fatalf("hint %q: FreshnessHint = %q, want original hint (never stale clean %q)", hint, out.Generation.FreshnessHint, staleClean)
		}
		if update == nil || update.Hold || update.CursorValue != cursorUnconfirmedSentinel ||
			update.ETag != "" || update.Serial != "" || update.WatermarkAt != "" || len(update.Metadata) != 0 {
			t.Fatalf("hint %q: update = %+v, want bare unconfirmed sentinel", hint, update)
		}
		if !strings.Contains(log.String(), `"cursor_decision":"advanced","reason":"other"`) {
			t.Fatalf("hint %q: log = %q, want advanced:other", hint, log.String())
		}
	}
}

// TestCursorReplayParity proves the cassette replay path takes the same
// cursor decisions as the live path: a complete cassette advances then reports
// unchanged on the round-tripped cursor, and a warning cassette emits the
// unconfirmed sentinel.
func TestCursorReplayParity(t *testing.T) {
	t.Parallel()

	handler := Handler{Now: func() time.Time { return cursorBaseTime }}
	single := map[string]any{"cassette_file": "kuberneteslive/testdata/replay-single-cluster.json"}
	claim := replayClaim("kubernetes_live:replay-single")

	first := serveWith(t, handler, claim, single)
	if first.result.State != sdk.ResultComplete || len(first.result.Facts) != 2 {
		t.Fatalf("State = %q facts = %d, want complete with 2 facts", first.result.State, len(first.result.Facts))
	}
	assertDecisions(t, first, "miss")
	if first.wireCursor(t)["cursor_value"] != first.result.Generation.FreshnessHint {
		t.Fatalf("replay cursor_value = %v, want the replay digest", first.wireCursor(t)["cursor_value"])
	}

	later := Handler{Now: func() time.Time { return cursorBaseTime.Add(time.Hour) }}
	host := hostCursorFromWire(t, first.wireCursor(t), cursorBaseTime)
	second := serveWith(t, later, claim, withHostCursor(single, host))
	if second.result.State != sdk.ResultUnchanged || len(second.result.Facts) != 0 {
		t.Fatalf("State = %q facts = %d, want unchanged with 0 facts", second.result.State, len(second.result.Facts))
	}
	assertValidResult(t, second.result)
	assertDecisions(t, second, "unchanged")

	// The same cursor against a different cassette path misses on the guard:
	// a cursor never confirms another recording.
	other := map[string]any{"cassette_file": "./kuberneteslive/testdata/replay-single-cluster.json"}
	third := serveWith(t, later, claim, withHostCursor(other, host))
	if third.result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete on a different cassette path", third.result.State)
	}
	assertDecisions(t, third, "miss:other")

	warn := serveWith(t, handler, replayClaim("kubernetes_live:replay-warn"),
		map[string]any{"cassette_file": "kuberneteslive/testdata/replay-warning-partial.json"})
	if warn.result.State != sdk.ResultPartial {
		t.Fatalf("State = %q, want partial", warn.result.State)
	}
	assertDecisions(t, warn, "advanced:other")
	assertUnconfirmedSentinel(t, warn)
}

// TestCursorFingerprintExcludesSecrets proves config_fingerprint moves with
// every operator setting that shapes emission and never with credential
// material: the assume-role external ID, userinfo or a token query on the
// source URI, or the fencing token.
func TestCursorFingerprintExcludesSecrets(t *testing.T) {
	t.Parallel()

	claim := handlerClaim()
	limits := ResourceUse{}.withDefaults()
	base := kuberneteslive.ClusterTarget{
		ClusterID: "ops-qa-1", Provider: "eks", Environment: "qa",
		SourceURI: "https://kubernetes.default.svc",
		AWS: &kuberneteslive.AWSTarget{Region: "us-east-1", AssumeRole: &kuberneteslive.AWSAssumeRole{
			Mode: centralAssumeRoleMode, RoleARN: "arn:aws:iam::123456789012:role/eshu", ExternalID: "ext-secret-1",
		}},
		EKS:                      &kuberneteslive.EKSTarget{ClusterName: "qa"},
		DisabledPlatformFamilies: []string{"grafana", "argocd"},
	}
	baseFP := liveConfigFingerprint(claim, base, limits)

	same := func(mutate func(*kuberneteslive.ClusterTarget)) string {
		target := base
		aws := *base.AWS
		role := *base.AWS.AssumeRole
		aws.AssumeRole = &role
		target.AWS = &aws
		target.DisabledPlatformFamilies = append([]string(nil), base.DisabledPlatformFamilies...)
		mutate(&target)
		return liveConfigFingerprint(claim, target, limits)
	}
	secretOnly := map[string]func(*kuberneteslive.ClusterTarget){
		"external id":     func(t *kuberneteslive.ClusterTarget) { t.AWS.AssumeRole.ExternalID = "ext-secret-2" },
		"source userinfo": func(t *kuberneteslive.ClusterTarget) { t.SourceURI = "https://user:pass@kubernetes.default.svc" },
		"source token":    func(t *kuberneteslive.ClusterTarget) { t.SourceURI = "https://kubernetes.default.svc?token=abc" },
		"fencing token":   func(t *kuberneteslive.ClusterTarget) { t.FencingToken = 99 },
		"family order":    func(t *kuberneteslive.ClusterTarget) { t.DisabledPlatformFamilies = []string{"argocd", "grafana"} },
		"no change":       func(*kuberneteslive.ClusterTarget) {},
	}
	for name, mutate := range secretOnly {
		if got := same(mutate); got != baseFP {
			t.Errorf("%s changed the fingerprint; it must not", name)
		}
	}
	shaping := map[string]func(*kuberneteslive.ClusterTarget){
		"cluster id":      func(t *kuberneteslive.ClusterTarget) { t.ClusterID = "ops-qa-2" },
		"provider":        func(t *kuberneteslive.ClusterTarget) { t.Provider = "gke" },
		"environment":     func(t *kuberneteslive.ClusterTarget) { t.Environment = "prod" },
		"display name":    func(t *kuberneteslive.ClusterTarget) { t.DisplayName = "QA" },
		"workload pool":   func(t *kuberneteslive.ClusterTarget) { t.GCPWorkloadPool = "p.svc.id.goog" },
		"source uri":      func(t *kuberneteslive.ClusterTarget) { t.SourceURI = "https://other.example" },
		"region":          func(t *kuberneteslive.ClusterTarget) { t.AWS.Region = "us-west-2" },
		"role arn":        func(t *kuberneteslive.ClusterTarget) { t.AWS.AssumeRole.RoleARN = "arn:aws:iam::123456789012:role/x" },
		"eks cluster":     func(t *kuberneteslive.ClusterTarget) { t.EKS = &kuberneteslive.EKSTarget{ClusterName: "qa2"} },
		"disabled family": func(t *kuberneteslive.ClusterTarget) { t.DisabledPlatformFamilies = []string{"argocd"} },
	}
	for name, mutate := range shaping {
		if got := same(mutate); got == baseFP {
			t.Errorf("%s did not change the fingerprint; it must", name)
		}
	}
	otherInstance := claim
	otherInstance.InstanceID = "k8s-other"
	if liveConfigFingerprint(otherInstance, base, limits) == baseFP {
		t.Error("collector instance id did not change the fingerprint")
	}
	smaller := limits
	smaller.MaxRecordsPerClaim--
	if liveConfigFingerprint(claim, base, smaller) == baseFP {
		t.Error("record budget did not change the fingerprint")
	}
}
