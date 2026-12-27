// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	collector "github.com/eshu-hq/eshu-collector-kubernetes-live"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

// TestSeededBinaryStillServesClaim guards the seed subcommand while the claim
// plane gains cassette replay: the `seed` dispatch still installs the binary
// and manifest, and the same binary entrypoint still serves one claim from
// stdin — here a credential-free cassette replay, proving the seeded binary
// serves claims without a live backend behind it.
func TestSeededBinaryStillServesClaim(t *testing.T) {
	t.Parallel()

	dest := filepath.Join(t.TempDir(), "component")
	var seedStdout, seedStderr bytes.Buffer
	if err := run(context.Background(), []string{"seed", "--dest", dest},
		strings.NewReader(""), &seedStdout, &seedStderr, getenv); err != nil {
		t.Fatalf("run(seed) error = %v", err)
	}
	for _, name := range []string{"collector", "manifest.yaml"} {
		if _, err := os.Stat(filepath.Join(dest, name)); err != nil {
			t.Fatalf("seeded %s: %v", name, err)
		}
	}

	claim := sdk.Claim{
		ComponentID:   collector.ComponentID,
		InstanceID:    "k8s-seed-replay-test",
		CollectorKind: collector.CollectorKind,
		SourceSystem:  collector.SourceSystem,
		Scope:         sdk.Scope{ID: "kubernetes_live:replay-single", Kind: "cluster"},
		SourceRunID:   "run-seed-1",
		GenerationID:  "generation-seed-1",
		WorkItemID:    "work-seed-1",
		FencingToken:  "9",
		Attempt:       1,
		Deadline:      time.Now().Add(time.Hour).UTC(),
		ConfigHandle:  "component-config:kubernetes-live",
	}
	raw, err := json.Marshal(collector.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1, Claim: claim, Contract: collector.Contract(),
		Config: map[string]any{
			"cassette_file": "../../kuberneteslive/testdata/replay-single-cluster.json",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if err := run(context.Background(), nil,
		strings.NewReader(string(raw)), &stdout, &stderr, getenv); err != nil {
		t.Fatalf("run(claim) error = %v", err)
	}
	var result sdk.Result
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil {
		t.Fatalf("decode result: %v", err)
	}
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete", result.State)
	}
	if len(result.Facts) != 2 {
		t.Fatalf("Facts = %d, want 2 replayed facts", len(result.Facts))
	}
}

// TestClaimStdoutCarriesHostScopeCursor proves the binary's stdio wiring: the
// claim line carries the additive top-level cursor object the handler decided,
// and the cursor round-tripped through host_scope_cursor turns the next claim
// over the same recording into unchanged with zero facts.
func TestClaimStdoutCarriesHostScopeCursor(t *testing.T) {
	t.Parallel()

	claim := sdk.Claim{
		ComponentID:   collector.ComponentID,
		InstanceID:    "k8s-cursor-replay-test",
		CollectorKind: collector.CollectorKind,
		SourceSystem:  collector.SourceSystem,
		Scope:         sdk.Scope{ID: "kubernetes_live:replay-single", Kind: "cluster"},
		SourceRunID:   "run-cursor-1",
		GenerationID:  "generation-cursor-1",
		WorkItemID:    "work-cursor-1",
		FencingToken:  "9",
		Attempt:       1,
		Deadline:      time.Now().Add(time.Hour).UTC(),
		ConfigHandle:  "component-config:kubernetes-live",
	}
	serve := func(config map[string]any) (map[string]any, string) {
		t.Helper()
		raw, err := json.Marshal(collector.Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1, Claim: claim, Contract: collector.Contract(), Config: config,
		})
		if err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if err := run(context.Background(), nil, strings.NewReader(string(raw)), &stdout, &stderr, getenv); err != nil {
			t.Fatalf("run(claim) error = %v", err)
		}
		if strings.Count(stdout.String(), "\n") != 1 {
			t.Fatalf("stdout = %q, want exactly one result line", stdout.String())
		}
		var wire map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &wire); err != nil {
			t.Fatalf("decode stdout: %v", err)
		}
		return wire, stderr.String()
	}

	config := map[string]any{"cassette_file": "../../kuberneteslive/testdata/replay-single-cluster.json"}
	first, firstLog := serve(config)
	if first["state"] != string(sdk.ResultComplete) {
		t.Fatalf("state = %v, want complete", first["state"])
	}
	cursor, ok := first["cursor"].(map[string]any)
	if !ok || cursor["cursor_value"] == nil || cursor["metadata"] == nil {
		t.Fatalf("cursor = %v, want cursor_value and metadata", first["cursor"])
	}
	if !strings.Contains(firstLog, `"cursor_decision":"miss"`) {
		t.Fatalf("stderr = %q, want a miss decision line", firstLog)
	}

	next := map[string]any{
		"cassette_file": config["cassette_file"],
		"host_scope_cursor": map[string]any{
			"cursor_value": cursor["cursor_value"],
			"metadata":     cursor["metadata"],
			"cas_version":  float64(1),
			"updated_at":   time.Now().UTC().Format(time.RFC3339),
		},
	}
	second, secondLog := serve(next)
	if second["state"] != string(sdk.ResultUnchanged) {
		t.Fatalf("state = %v, want unchanged", second["state"])
	}
	if facts, _ := second["facts"].([]any); len(facts) != 0 {
		t.Fatalf("facts = %d, want 0 on unchanged", len(facts))
	}
	if !strings.Contains(secondLog, `"cursor_decision":"unchanged"`) {
		t.Fatalf("stderr = %q, want an unchanged decision line", secondLog)
	}
	if got, _ := second["cursor"].(map[string]any); got["cursor_value"] != cursor["cursor_value"] {
		t.Fatalf("cursor = %v, want the preserved cursor", second["cursor"])
	}
}
