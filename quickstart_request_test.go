// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"slices"
	"sort"
	"testing"
	"time"

	corecollector "github.com/eshu-hq/eshu-collector-kubernetes-live/collector"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

const quickstartFixture = "examples/quickstart-request.json"

var updateQuickstart = flag.Bool("update-quickstart", false, "rewrite "+quickstartFixture+" from Contract()")

// quickstartRequest is the request the README quickstart pipes into the
// binary: one claim for the checked-in single-cluster cassette, carrying the
// current manifest contract. The deadline is far in the future so the
// fixture never goes stale.
func quickstartRequest() Request {
	return Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim: sdk.Claim{
			ComponentID:   ComponentID,
			InstanceID:    "quickstart",
			CollectorKind: CollectorKind,
			SourceSystem:  SourceSystem,
			Scope:         sdk.Scope{ID: "kubernetes_live:replay-single", Kind: "cluster"},
			SourceRunID:   "quickstart-run-1",
			GenerationID:  "quickstart-generation-1",
			WorkItemID:    "quickstart-work-1",
			FencingToken:  "1",
			Attempt:       1,
			Deadline:      time.Date(2099, 12, 31, 23, 59, 59, 0, time.UTC),
			ConfigHandle:  "component-config:kubernetes-live",
		},
		Contract: Contract(),
		Config:   map[string]any{"cassette_file": "collector/testdata/replay-single-cluster.json"},
	}
}

// TestQuickstartRequestFixtureServesFromCassette keeps the committed
// examples/quickstart-request.json runnable: the README quickstart pipes it
// into the binary, so it must match the request built from the current
// manifest contract and replay the checked-in cassette with no cluster or
// credentials. After a manifest change, regenerate it with
// `go test . -run TestQuickstartRequestFixtureServesFromCassette -update-quickstart`.
func TestQuickstartRequestFixtureServesFromCassette(t *testing.T) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(quickstartRequest()); err != nil {
		t.Fatal(err)
	}
	if *updateQuickstart {
		if err := os.WriteFile(quickstartFixture, buf.Bytes(), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	committed, err := os.ReadFile(quickstartFixture)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(committed, buf.Bytes()) {
		t.Fatalf("%s is out of date with Contract(); run `go test . -run TestQuickstartRequestFixtureServesFromCassette -update-quickstart`", quickstartFixture)
	}

	request, err := ParseRequest(bytes.NewReader(committed))
	if err != nil {
		t.Fatalf("ParseRequest() error = %v", err)
	}
	result, err := Handler{}.Handle(context.Background(), request)
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, want complete", result.State)
	}
	// The README promises exactly two typed facts; pin the count and the
	// kind multiset so the claim cannot drift from the cassette replay.
	gotKinds := make([]string, 0, len(result.Facts))
	for _, fact := range result.Facts {
		gotKinds = append(gotKinds, fact.Kind)
	}
	sort.Strings(gotKinds)
	wantKinds := []string{corecollector.KubernetesPodTemplateFactKind, corecollector.KubernetesRelationshipFactKind}
	sort.Strings(wantKinds)
	if len(result.Facts) != 2 || !slices.Equal(gotKinds, wantKinds) {
		t.Fatalf("quickstart fact kinds = %v (%d facts), want %v", gotKinds, len(result.Facts), wantKinds)
	}
	if _, err := sdk.NewValidator(Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
}
