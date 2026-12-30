// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/scopecursor"
)

// The host-owned scope cursor is a Class D canonical
// snapshot-digest cursor here. Every claim still lists the
// whole cluster; the cursor value is the snapshot's canonical FreshnessHint
// ("complete:<sha256>" over sorted fact keys and payloads, timestamps and
// run-scoped IDs excluded). A guard-matching cursor equal to the new digest
// lets a clean complete claim report unchanged with zero facts instead of
// re-emitting the snapshot. There is no watch stream and no partial-slice
// complete: the host treats a complete as a full snapshot, so only a full,
// clean collection may advance to a clean digest or confirm unchanged.
// Because core Eshu overwrites ingestion_scopes.active_generation_id on both
// ResultPartial and degraded ResultComplete, any committed partial or degraded
// result advances the cursor to cursorUnconfirmedSentinel rather than holding
// a prior clean digest pinned over a degraded active generation.

const (
	// cursorDigestVersion names the digest algorithm the cursor value was
	// computed with. Bump it whenever snapshotFreshnessHint or the emitted
	// fact shape changes, so every stored cursor misses and forces a full
	// emit.
	cursorDigestVersion = "k8s-live-cursor-v1"
	// cursorBackstopMaxAge forces a full emit once the last full emission
	// recorded in full_at is at least this old, whatever the digest says.
	cursorBackstopMaxAge = 24 * time.Hour
	// cleanDigestPrefix is the FreshnessHint prefix of a full-coverage
	// snapshot; a "partial:" hint can never advance to a clean digest or
	// confirm unchanged.
	cleanDigestPrefix = "complete:"
	// cursorUnconfirmedSentinel is emitted as cursor_value (with hold:false
	// and empty etag/serial/watermark_at/metadata) on any committed partial
	// or degraded complete result so any prior clean digest is overwritten
	// instead of left pinned. It lacks cleanDigestPrefix and guard metadata,
	// so it can never match a subsequent claim as unchanged.
	cursorUnconfirmedSentinel = "kubernetes-live-unconfirmed"
)

// hostCursor is the host-injected cursor state for one claim, extracted from
// Request.Config before any config parsing. A malformed or oversized
// injection fails open: found is false and invalidReason names why, so the
// claim runs a full scan instead of failing terminal.
type hostCursor struct {
	state         scopecursor.State
	found         bool
	invalidReason string
}

// cursorPlan carries the cursor inputs completeResult needs: the extracted
// host state and the fingerprint of the effective configuration the claim
// ran with.
type cursorPlan struct {
	cursor      hostCursor
	fingerprint string
}

// extractHostCursor strips host_scope_cursor from the request config and
// returns the remaining config for the strict decoders. The caller's map is
// never mutated.
func extractHostCursor(config map[string]any) (hostCursor, map[string]any) {
	state, found, stripped, invalidReason := scopecursor.ExtractFromConfig(config)
	return hostCursor{state: state, found: found, invalidReason: invalidReason}, stripped
}

// fingerprintInput is the fixed, ordered struct hashed into
// config_fingerprint. It holds only non-secret, operator-declared settings
// that shape the emitted facts. Credentials never reach it: cluster auth
// (kubeconfig tokens, CAs, service-account tokens, AWS keys) resolves from
// the process environment behind the client factory, and the assume-role
// external ID is deliberately left out. The fencing token is excluded
// because it changes per claim. The source URI is included because the
// snapshot digest does not cover fact source references.
type fingerprintInput struct {
	Mode                     string   `json:"mode"`
	CollectorInstanceID      string   `json:"collector_instance_id"`
	ScopeID                  string   `json:"scope_id"`
	CassettePath             string   `json:"cassette_path,omitempty"`
	ClusterID                string   `json:"cluster_id,omitempty"`
	DisplayName              string   `json:"display_name,omitempty"`
	Provider                 string   `json:"provider,omitempty"`
	Environment              string   `json:"environment,omitempty"`
	GCPWorkloadPool          string   `json:"gcp_workload_pool,omitempty"`
	SourceURI                string   `json:"source_uri,omitempty"`
	AWSRegion                string   `json:"aws_region,omitempty"`
	AssumeRoleARN            string   `json:"assume_role_arn,omitempty"`
	EKSClusterName           string   `json:"eks_cluster_name,omitempty"`
	DisabledPlatformFamilies []string `json:"disabled_platform_families,omitempty"`
	MaxRecordsPerClaim       int      `json:"max_records_per_claim"`
	MaxPayloadBytes          int      `json:"max_payload_bytes"`
	MaxResultBytes           int      `json:"max_result_bytes"`
}

// liveConfigFingerprint hashes the effective non-secret live-target
// configuration of one claim.
func liveConfigFingerprint(claim sdk.Claim, target kuberneteslive.ClusterTarget, limits ResourceUse) string {
	input := fingerprintInput{
		Mode:                "live",
		CollectorInstanceID: claim.InstanceID,
		ScopeID:             claim.Scope.ID,
		ClusterID:           target.ClusterID,
		DisplayName:         target.DisplayName,
		Provider:            target.Provider,
		Environment:         target.Environment,
		GCPWorkloadPool:     target.GCPWorkloadPool,
		SourceURI:           kuberneteslive.SanitizeSourceURI(target.SourceURI),
		MaxRecordsPerClaim:  limits.MaxRecordsPerClaim,
		MaxPayloadBytes:     limits.MaxPayloadBytes,
		MaxResultBytes:      limits.MaxResultBytes,
	}
	if target.AWS != nil {
		input.AWSRegion = target.AWS.Region
		if target.AWS.AssumeRole != nil {
			input.AssumeRoleARN = target.AWS.AssumeRole.RoleARN
		}
	}
	if target.EKS != nil {
		input.EKSClusterName = target.EKS.ClusterName
	}
	input.DisabledPlatformFamilies = sortedFamilies(target.DisabledPlatformFamilies)
	return hashFingerprint(input)
}

// replayConfigFingerprint hashes the effective configuration of one cassette
// replay claim: the cassette path and claimed scope select the recorded
// snapshot, so a different cassette never confirms another's cursor.
func replayConfigFingerprint(claim sdk.Claim, replay cassetteRef, limits ResourceUse) string {
	return hashFingerprint(fingerprintInput{
		Mode:                "cassette",
		CollectorInstanceID: claim.InstanceID,
		ScopeID:             claim.Scope.ID,
		CassettePath:        replay.Path,
		MaxRecordsPerClaim:  limits.MaxRecordsPerClaim,
		MaxPayloadBytes:     limits.MaxPayloadBytes,
		MaxResultBytes:      limits.MaxResultBytes,
	})
}

func sortedFamilies(families []string) []string {
	if len(families) == 0 {
		return nil
	}
	out := slices.Clone(families)
	slices.Sort(out)
	return slices.Compact(out)
}

func hashFingerprint(input fingerprintInput) string {
	// A fixed struct of strings, ints, and a string slice always marshals;
	// the error branch only guards against a future field type, and an
	// empty fingerprint never guard-matches, so it fails toward a full emit.
	encoded, err := json.Marshal(input)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(encoded)
	return hex.EncodeToString(sum[:])
}

// applyHostCursor decides the cursor for one completed result and, when a
// valid matching cursor confirms a clean complete snapshot, replaces the
// result with an unchanged outcome. It writes one cursor_decision line for
// every non-failure result that reaches it.
//
//   - retryable and terminal results never carry a cursor and log no decision.
//   - partial or degraded complete results (any warning fact, partial/warning/
//     failure status, or hint without the complete: prefix) keep every fact
//     and their own freshness_hint (never copying a stale clean hint) and
//     advance the cursor to cursorUnconfirmedSentinel (hold:false, empty
//     etag/serial/watermark_at/metadata) so a prior clean digest is never
//     left pinned over a degraded active generation.
//   - a clean complete result whose digest equals a guard-matching cursor
//     younger than the backstop (and not the unconfirmed sentinel) becomes
//     unchanged with the cursor preserved.
//   - any other clean complete result emits in full and advances the cursor
//     to its digest with fresh guard metadata.
func applyHostCursor(ctx context.Context, result sdk.Result, plan cursorPlan, now time.Time, logger *slog.Logger) (sdk.Result, *scopecursor.Update) {
	switch result.State {
	case sdk.ResultRetryable, sdk.ResultTerminal:
		return result, nil
	}
	digest := result.Generation.FreshnessHint
	if degradedResult(result) || !strings.HasPrefix(digest, cleanDigestPrefix) {
		// Under collector/v0.6.0's closed reason vocabulary, degraded/unconfirmed
		// sentinel advances normalize to "other".
		scopecursor.LogDecisionContext(ctx, logger, scopecursor.DecisionAdvanced, "other")
		return result, &scopecursor.Update{CursorValue: cursorUnconfirmedSentinel}
	}
	cursor := plan.cursor
	decision, reason := scopecursor.DecisionAdvanced, ""
	switch {
	case !cursor.found:
		decision = scopecursor.DecisionMiss
	case cursor.state.CursorValue == cursorUnconfirmedSentinel:
		// Under collector/v0.6.0's closed reason vocabulary, unconfirmed-sentinel
		// recovery misses and guard-mismatch misses both normalize to "other".
		decision, reason = scopecursor.DecisionMiss, "other"
	case !scopecursor.GuardMatch(cursor.state, plan.fingerprint, cursorDigestVersion):
		decision, reason = scopecursor.DecisionMiss, "other"
	case scopecursor.BackstopDue(cursor.state, now, cursorBackstopMaxAge):
		decision = scopecursor.DecisionBackstopForced
	case cursor.state.CursorValue == digest:
		scopecursor.LogDecisionContext(ctx, logger, scopecursor.DecisionUnchanged, "")
		return unchangedResult(result), &scopecursor.Update{
			CursorValue: cursor.state.CursorValue,
			Metadata:    maps.Clone(cursor.state.Metadata),
		}
	}
	scopecursor.LogDecisionContext(ctx, logger, decision, reason)
	return result, &scopecursor.Update{
		CursorValue: digest,
		Metadata:    scopecursor.NewMetadata(plan.fingerprint, cursorDigestVersion, now, nil),
	}
}

// unchangedResult turns a clean complete result into the zero-fact unchanged
// outcome: the claim and generation identity, observed time, and digest stay;
// facts drop and the one status is a zero-count progress status.
func unchangedResult(result sdk.Result) sdk.Result {
	return sdk.Result{
		ProtocolVersion: result.ProtocolVersion,
		State:           sdk.ResultUnchanged,
		Claim:           result.Claim,
		Generation: sdk.Generation{
			ID:            result.Generation.ID,
			ObservedAt:    result.Generation.ObservedAt,
			FreshnessHint: result.Generation.FreshnessHint,
		},
		Statuses: []sdk.Status{{Class: sdk.StatusProgress, FactCount: 0}},
	}
}

// degradedResult reports whether a result is anything short of a clean, full
// complete snapshot: a non-complete state, any warning or failure status, any
// partial flag or warning count, or any in-band warning fact. Warning facts
// count even on a non-partial snapshot: invalid_owner_reference and
// selector_ambiguous warnings are emitted without marking the generation
// partial, and a snapshot carrying them must not confirm a cursor.
func degradedResult(result sdk.Result) bool {
	if result.State != sdk.ResultComplete {
		return true
	}
	for _, status := range result.Statuses {
		if status.Class == sdk.StatusWarning || status.Class == sdk.StatusFailure ||
			status.Partial || status.WarningCount > 0 {
			return true
		}
	}
	for _, fact := range result.Facts {
		if fact.Kind == FactKindWarning || fact.Kind == FactKindSecretsIAMCoverageWarning {
			return true
		}
	}
	return false
}
