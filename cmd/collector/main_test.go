// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// TestMainExitsNonZeroOnBadArguments proves the binary entrypoint reports a
// usage failure on stderr and exits 1 instead of serving a claim.
func TestMainExitsNonZeroOnBadArguments(t *testing.T) {
	t.Parallel()

	cmd := exec.Command("go", "run", ".", "--bogus-argument")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatal("main(--bogus-argument) exited 0, want non-zero")
	}
	if !strings.Contains(stderr.String(), "collector:") {
		t.Fatalf("stderr = %q, want the collector: failure line", stderr.String())
	}
}

func liveClaim(t *testing.T) sdk.Claim {
	t.Helper()
	scopeID, err := kuberneteslive.ClusterScopeID("ops-qa-1")
	if err != nil {
		t.Fatal(err)
	}
	return sdk.Claim{
		ComponentID:   collector.ComponentID,
		InstanceID:    "k8s-qa-1",
		CollectorKind: collector.CollectorKind,
		SourceSystem:  collector.SourceSystem,
		Scope:         sdk.Scope{ID: scopeID, Kind: "cluster"},
		SourceRunID:   "run-1",
		GenerationID:  "generation-1",
		WorkItemID:    "work-1",
		FencingToken:  "7",
		Attempt:       1,
		Deadline:      time.Now().Add(time.Hour).UTC(),
		ConfigHandle:  "component-config:kubernetes-live",
	}
}

func liveRequestWith(t *testing.T, claim sdk.Claim) string {
	t.Helper()
	raw, err := json.Marshal(collector.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1, Claim: claim, Contract: collector.Contract(),
		Config: map[string]any{
			"targets": []any{map[string]any{
				"cluster_id": "ops-qa-1",
				"source_uri": "https://kubernetes.default.svc",
			}},
			"limits": map[string]any{
				"claimTimeoutSeconds": 300,
				"maxPayloadBytes":     1048576,
				"maxRecordsPerClaim":  50000,
				"maxResultBytes":      50331648,
			},
			"host_github_app_token": map[string]any{
				"token":    "minted-per-claim",
				"scope_id": "cluster-scope",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func getenv(key string) string { return "" }

// TestRunClaimProvesConfigAcceptanceWithoutACluster is the binary-level proof
// that a live-shaped SDK request is accepted: with no cluster backend the
// binary still decodes the host envelope and serves a valid result. The
// result is retryable collection_failed — the config was accepted and the
// scope matched, and the missing backend is a transient fuel problem, not a
// poison claim — never terminal, never invalid_config, never a process error.
func TestRunClaimProvesConfigAcceptanceWithoutACluster(t *testing.T) {
	t.Parallel()

	claim := liveClaim(t)
	request := liveRequestWith(t, claim)
	for _, args := range [][]string{nil, {"--sdk-stdio"}} {
		var stdout, stderr bytes.Buffer
		err := run(context.Background(), args, strings.NewReader(request), &stdout, &stderr, getenv)
		if err != nil {
			t.Fatalf("run(%v) error = %v", args, err)
		}
		decoder := json.NewDecoder(&stdout)
		decoder.DisallowUnknownFields()
		var result sdk.Result
		if err := decoder.Decode(&result); err != nil {
			t.Fatalf("decode result: %v", err)
		}
		if result.State != sdk.ResultRetryable {
			t.Fatalf("State = %q, want retryable (no cluster backend is transient)", result.State)
		}
		if len(result.Statuses) != 1 || result.Statuses[0].FailureClass != collector.FailureCollection {
			t.Fatalf("Statuses = %+v, want one collection_failed", result.Statuses)
		}
		if len(result.Facts) != 0 {
			t.Fatal("failed result carries facts")
		}
		if roundTripped := roundTripClaim(t, claim); !reflect.DeepEqual(result.Claim, roundTripped) {
			t.Fatalf("Claim was not echoed: %+v", result.Claim)
		}
		// The binary logs exactly one bounded diagnostic line per claim.
		trimmed := strings.TrimSpace(stderr.String())
		lines := strings.Split(trimmed, "\n")
		if len(lines) != 1 || strings.TrimSpace(lines[0]) == "" {
			t.Fatalf("stderr = %q, want exactly one non-empty log line", stderr.String())
		}
	}
}

// opsQaScopeID is the durable in-tree scope for cluster ops-qa, pinned by the
// IaC activation contract test (script/test-ops-qa-kubernetes-live-activation.sh).
const opsQaScopeID = "kubernetes_live:c2b78f00b6cb961ca37f54d181fed51c2c2f0c70ef8ff4ef3cb975d7d871cc29"

// opsQaClaim returns the exact ops-qa activation shape: a single target with
// cluster_id ops-qa, source_uri k8s://ops-qa, and the top-level snake_case
// budget envelope, claimed at fencing token 1 like the terminal ops-qa
// claims. It must never fail terminal collection_failed from a nil factory:
// with a backend configured the binary collects, and with the backend
// unreachable the failure is retryable, never a terminal missing-backend.
func opsQaClaim(t *testing.T) sdk.Claim {
	t.Helper()
	return sdk.Claim{
		ComponentID:   collector.ComponentID,
		InstanceID:    "k8s-live-cx-ops-qa-proof",
		CollectorKind: collector.CollectorKind,
		SourceSystem:  collector.SourceSystem,
		Scope:         sdk.Scope{ID: opsQaScopeID, Kind: "cluster"},
		SourceRunID:   "run-ops-qa-proof",
		GenerationID:  "generation-ops-qa-proof",
		WorkItemID:    "work-ops-qa-proof",
		FencingToken:  "1",
		Attempt:       1,
		Deadline:      time.Now().Add(time.Hour).UTC(),
		ConfigHandle:  "component-config:kubernetes-live",
	}
}

// opsQaRequest renders the ops-qa activation shape the way the extension host
// forwards it: one target object plus the host envelope (top-level limits and
// a minted host_* credential the satellite accepts and ignores).
func opsQaRequest(t *testing.T) string {
	t.Helper()
	raw, err := json.Marshal(collector.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           opsQaClaim(t),
		Contract:        collector.Contract(),
		Config: map[string]any{
			"cluster_id":   "ops-qa",
			"display_name": "ops-qa EKS",
			"provider":     "eks",
			"environment":  "ops-qa",
			"source_uri":   "k8s://ops-qa",
			"limits": map[string]any{
				"max_records_per_claim": 50000,
				"max_payload_bytes":     1048576,
				"max_result_bytes":      50331648,
				"claim_timeout_seconds": 300,
			},
			"host_github_app_token": map[string]any{
				"token":    "minted-per-claim",
				"scope_id": "cluster-scope",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

// noBackendGetenv points the client factory at a kubeconfig path that cannot
// exist, so the test is hermetic: it never touches in-cluster files, the
// ambient ~/.kube/config, or the network, and the only observable is how the
// binary reports a claim the factory cannot serve.
func noBackendGetenv(key string) string {
	if key == "KUBECONFIG" {
		return "/nonexistent/eshu-test-kubeconfig"
	}
	return ""
}

// TestRunClaimServesOpsQaClaimWithoutTerminalFactoryFailure is the issue #4
// regression: v0.1.0 built the Handler with a nil ClientFactory, so every
// ops-qa claim served terminal collection_failed with zero facts. The wired
// binary must never report that shape again. With the backend unreachable
// the deterministic outcome is pinned: retryable state, a single
// collection_failed status, and no facts.
func TestRunClaimServesOpsQaClaimWithoutTerminalFactoryFailure(t *testing.T) {
	t.Parallel()

	var stdout, stderr bytes.Buffer
	err := run(context.Background(), nil, strings.NewReader(opsQaRequest(t)), &stdout, &stderr, noBackendGetenv)
	if err != nil {
		t.Fatalf("run() error = %v; a served claim is a result, not a process error", err)
	}
	var result sdk.Result
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.State != sdk.ResultRetryable {
		t.Fatalf("State = %q, want retryable (an unreachable backend is transient)", result.State)
	}
	if len(result.Statuses) != 1 || result.Statuses[0].FailureClass != collector.FailureCollection {
		t.Fatalf("Statuses = %+v, want a single collection_failed", result.Statuses)
	}
	if len(result.Facts) != 0 {
		t.Fatalf("Facts = %d, want empty on a collection failure", len(result.Facts))
	}
}

// roundTripClaim normalizes a claim through JSON so the test can compare it
// with the decoded echo: time.Time loses its monotonic reading on the wire.
func roundTripClaim(t *testing.T, claim sdk.Claim) sdk.Claim {
	t.Helper()
	raw, err := json.Marshal(claim)
	if err != nil {
		t.Fatal(err)
	}
	var got sdk.Claim
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	return got
}

// TestRunClaimReportsConfigFailureAsTerminalResultNotCrash proves a claim for
// an unconfigured cluster is a bounded terminal result instead of a crash.
func TestRunClaimReportsConfigFailureAsTerminalResultNotCrash(t *testing.T) {
	t.Parallel()

	claim := liveClaim(t)
	claim.Scope.ID = "kubernetes_live:does-not-match-any-target"
	raw := liveRequestWith(t, claim)
	var stdout, stderr bytes.Buffer
	err := run(context.Background(), nil, strings.NewReader(raw), &stdout, &stderr, func(string) string { return "" })
	if err != nil {
		t.Fatalf("run() error = %v; a config failure is a bounded terminal result", err)
	}
	var result sdk.Result
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.State != sdk.ResultTerminal || result.Statuses[0].FailureClass != collector.FailureInvalidConfig {
		t.Fatalf("result = %+v", result)
	}
}

// TestRunRejectsBadInvocations proves malformed invocations fail the process
// loudly instead of emitting a result.
func TestRunRejectsBadInvocations(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		args  []string
		stdin string
	}{
		"empty stdin":      {nil, ""},
		"garbage stdin":    {nil, "{nope"},
		"extra argument":   {[]string{"serve"}, "{}"},
		"unknown flag":     {[]string{"--nope"}, "{}"},
		"wrong protocol":   {nil, `{"protocol_version":"x"}`},
		"unknown seed arg": {[]string{"seed", "extra"}, ""},
		"seed no dest":     {[]string{"seed"}, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var stdout, stderr bytes.Buffer
			if err := run(context.Background(), tc.args, strings.NewReader(tc.stdin), &stdout, &stderr, getenv); err == nil {
				t.Fatal("run() error = nil, want failure")
			}
			if stdout.Len() != 0 {
				t.Fatalf("a rejected invocation wrote %q to stdout", stdout.String())
			}
		})
	}
}

type errWriter struct{}

var errTestWrite = errors.New("test stdout write failure")

func (errWriter) Write([]byte) (int, error) { return 0, errTestWrite }

// TestRunClaimReportsADeadHostCancel proves a cancelled host context returns
// the cancellation error instead of a committed result.
func TestRunClaimReportsADeadHostCancel(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var stdout, stderr bytes.Buffer
	err := runClaim(ctx, nil, strings.NewReader(opsQaRequest(t)), &stdout, &stderr, noBackendGetenv, time.Now)
	if err == nil {
		t.Fatal("runClaim(cancelled) error = nil, want the cancellation")
	}
}

// TestRunClaimReportsAnUnwritableStdout proves a broken pipe surfaces as an
// error instead of a silent truncation.
func TestRunClaimReportsAnUnwritableStdout(t *testing.T) {
	t.Parallel()

	var stderr bytes.Buffer
	err := runClaim(context.Background(), nil, strings.NewReader(opsQaRequest(t)), errWriter{}, &stderr, noBackendGetenv, time.Now)
	if err == nil {
		t.Fatal("runClaim(broken stdout) error = nil, want the write failure")
	}
}

// TestRunClaimLogsEKSAuthFailureAsJSONOnStderr proves the binary wires
// clientgo.WithLogger with a JSON handler on stderr so EKS auth failures emit
// structured JSON matching the handler's own stderr lines instead of falling
// back to slog.Default text output.
func TestRunClaimLogsEKSAuthFailureAsJSONOnStderr(t *testing.T) {
	emptyFile := filepath.Join(t.TempDir(), "empty-aws-file")
	if err := os.WriteFile(emptyFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_CONFIG_FILE", emptyFile)
	t.Setenv("AWS_SHARED_CREDENTIALS_FILE", emptyFile)
	t.Setenv("AWS_PROFILE", "nonexistent-eshu-test-profile")
	t.Setenv("AWS_EC2_METADATA_DISABLED", "true")

	const testExtID = "eshu-secret-external-id"
	claim := liveClaim(t)
	raw, err := json.Marshal(collector.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        collector.Contract(),
		Config: map[string]any{
			"cluster_id": "ops-qa-1",
			"provider":   "eks",
			"source_uri": "https://kubernetes.default.svc",
			"aws": map[string]any{
				"region": "us-east-1",
				"assume_role": map[string]any{
					"mode":        "central_assume_role",
					"role_arn":    "arn:aws:iam::111122223333:role/eshu-test-role",
					"external_id": testExtID,
				},
			},
			"eks": map[string]any{
				"cluster_name": "ops-qa",
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), nil, strings.NewReader(string(raw)), &stdout, &stderr, getenv); err != nil {
		t.Fatalf("run() error = %v; a failed EKS auth is a retryable result, not a process error", err)
	}
	var result sdk.Result
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.State != sdk.ResultRetryable {
		t.Fatalf("State = %q, want retryable", result.State)
	}
	if len(result.Statuses) != 1 || result.Statuses[0].FailureClass != collector.FailureCollection {
		t.Fatalf("Statuses = %+v, want one collection_failed", result.Statuses)
	}
	if strings.Contains(stderr.String(), testExtID) || strings.Contains(stdout.String(), testExtID) {
		t.Fatalf("output leaked external_id: stderr=%q stdout=%q", stderr.String(), stdout.String())
	}

	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("stderr lines = %d (%q), want 2 JSON lines (eks auth failure + claim failure)", len(lines), stderr.String())
	}
	var sawEKS, sawClaim bool
	for _, line := range lines {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("stderr line %q is not valid JSON: %v", line, err)
		}
		if record["message"] == "kubernetes live eks auth failed" {
			sawEKS = true
			if record["phase"] != "discovery" ||
				record["cluster_id"] != "ops-qa-1" ||
				record["aws_region"] != "us-east-1" ||
				record["eks_auth_stage"] != "load_config" ||
				record["service_name"] != collector.ServiceName ||
				record["component"] != collector.CollectorKind ||
				record["runtime_role"] != "collector" ||
				record["severity_text"] != "ERROR" {
				t.Fatalf("eks auth log record = %v, want canonical telemetrycontract fields for discovery/ops-qa-1/us-east-1/load_config", record)
			}
			if traceID, _ := record["trace_id"].(string); traceID == "" {
				t.Fatalf("eks auth log record missing active trace_id: %v", record)
			}
		}
		if record["event"] == "kubernetes_live.claim" && record["failure_class"] == collector.FailureCollection {
			sawClaim = true
		}
	}
	if !sawEKS || !sawClaim {
		t.Fatalf("stderr = %q, want both eks auth JSON log and claim failure JSON log", stderr.String())
	}
}
