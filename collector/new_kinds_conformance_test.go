// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
)

// TestNewObjectKindsPassConformance proves the ten #39 object kinds and the
// enriched pod_template satisfy the full SDK publication contract (manifest,
// trusted coverage, pack payload schemas, claim/ref agreement, and the payload
// redaction walk, including the kubernetes_live Secret-reference carve-outs
// for secret_refs, tls_secret_names, and secret_type) on a snapshot that
// carries every one of them. The parity fixture cannot carry them: core's
// cassette recorder refuses the networking, policy, and autoscaling groups.
func TestNewObjectKindsPassConformance(t *testing.T) {
	t.Parallel()

	snapshot := collectCore(t, coreObjectsClient())
	present := proofKindMultiset(snapshot.Envelopes)
	for _, kind := range KubernetesObjectFactKinds() {
		if present[kind] == 0 {
			t.Fatalf("snapshot carries no %q fact; the proof must span every #39 kind", kind)
		}
	}
	result, err := ToSDKResult(proofClaim(snapshot.Scope, snapshot.Generation, 3), snapshot)
	if err != nil {
		t.Fatalf("ToSDKResult() error = %v", err)
	}

	manifest, coreFacts, schemas, reserved := proofK8sManifest()
	fixtures := proofK8sOnly([]sdkcollector.Result{result})
	report := conformance.Run(conformance.Request{
		Manifest:          manifest,
		Fixtures:          fixtures,
		Mode:              conformance.ModeFixture,
		ReservedFactKinds: reserved,
		CoreFacts:         coreFacts,
		PayloadSchemas:    schemas,
	})
	if !report.OK() {
		t.Fatalf("conformance findings = %#v, want passed", report.Findings)
	}
	if report.Summary.FactCount != len(fixtures[0].Facts) {
		t.Fatalf("FactCount = %d, want %d", report.Summary.FactCount, len(fixtures[0].Facts))
	}
	if err := conformance.ValidatePayloadSchemas(schemas, fixtures[0]); err != nil {
		t.Fatalf("payload schema: %v", err)
	}
}

// TestNewObjectKindsDigestIgnoresListOrder proves the content digest for the
// #39 kinds is independent of API list order.
func TestNewObjectKindsDigestIgnoresListOrder(t *testing.T) {
	t.Parallel()

	forward := coreObjectsClient()
	second := forward.nodes.Items[0]
	second.Meta.Name, second.Meta.UID = "node-b", "uid-node-b"
	forward.nodes.Items = append(forward.nodes.Items, second)
	reversed := coreObjectsClient()
	reversed.nodes.Items = []NodeObject{second, reversed.nodes.Items[0]}
	reversed.pods.Items[0].SecretRefs = []string{"db-creds"}
	forward.pods.Items[0].SecretRefs = []string{"db-creds", "db-creds"}
	if a, b := collectCore(t, forward).Generation.FreshnessHint, collectCore(t, reversed).Generation.FreshnessHint; a != b {
		t.Fatalf("list order changed the digest: %s vs %s", a, b)
	}
}
