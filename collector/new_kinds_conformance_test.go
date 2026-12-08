// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"encoding/json"
	"strings"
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

// TestSensitiveShapedSelectorKeysDropAfterMatching proves a sensitive-shaped
// key in a Service selector, Pod labels, a NetworkPolicy pod selector, or a
// PDB selector is dropped at envelope encoding, after selector matching ran
// on the raw maps: the selector_match relationships are unchanged, no emitted
// map carries the key, and the snapshot still passes the SDK conformance and
// redaction walk instead of being rejected.
func TestSensitiveShapedSelectorKeysDropAfterMatching(t *testing.T) {
	t.Parallel()

	const sensitiveKey = "secrets-store.csi.k8s.io/used"
	baseline := len(envelopesOfKind(collectCore(t, coreObjectsClient()).Envelopes, KubernetesRelationshipFactKind))
	client := coreObjectsClient()
	client.services.Items[0].Selector[sensitiveKey] = "true"
	client.services.Items[0].Meta.Labels[sensitiveKey] = "true"
	client.pods.Items[0].Meta.Labels[sensitiveKey] = "true"
	client.networkPolicies.Items[0].PodSelector[sensitiveKey] = "true"
	client.pdbs.Items[0].Selector[sensitiveKey] = "true"
	client.nodes.Items[0].Meta.Labels["example.com/token-rotation"] = "weekly"
	snapshot := collectCore(t, client)

	if got := len(envelopesOfKind(snapshot.Envelopes, KubernetesRelationshipFactKind)); got != baseline || baseline == 0 {
		t.Fatalf("relationship facts = %d, want the unfiltered baseline %d (> 0)", got, baseline)
	}
	for _, check := range []struct{ kind, field string }{
		{KubernetesServiceFactKind, "selector"},
		{KubernetesServiceFactKind, "labels"},
		{KubernetesNetworkPolicyFactKind, "pod_selector"},
		{KubernetesPDBFactKind, "selector"},
	} {
		got, _ := onlyPayload(t, snapshot.Envelopes, check.kind)[check.field].(map[string]any)
		if _, leaked := got[sensitiveKey]; leaked || got["app"] != "web" {
			t.Errorf("%s %s = %v, want app=web kept and %q dropped", check.kind, check.field, got, sensitiveKey)
		}
	}
	nodeLabels, _ := onlyPayload(t, snapshot.Envelopes, KubernetesNodeFactKind)["labels"].(map[string]any)
	if _, leaked := nodeLabels["example.com/token-rotation"]; leaked || nodeLabels["karpenter.sh/nodepool"] != "general" {
		t.Errorf("node labels = %v, want the sensitive-shaped key dropped and safe labels kept", nodeLabels)
	}
	for _, envelope := range envelopesOfKind(snapshot.Envelopes, KubernetesPodTemplateFactKind) {
		raw, _ := json.Marshal(envelope.Payload)
		if strings.Contains(string(raw), sensitiveKey) {
			t.Errorf("pod_template payload carries %q: %s", sensitiveKey, raw)
		}
	}
	result, err := ToSDKResult(proofClaim(snapshot.Scope, snapshot.Generation, 3), snapshot)
	if err != nil {
		t.Fatalf("ToSDKResult() error = %v", err)
	}
	manifest, coreFacts, schemas, reserved := proofK8sManifest()
	report := conformance.Run(conformance.Request{
		Manifest: manifest, Fixtures: proofK8sOnly([]sdkcollector.Result{result}), Mode: conformance.ModeFixture,
		ReservedFactKinds: reserved, CoreFacts: coreFacts, PayloadSchemas: schemas,
	})
	if !report.OK() {
		t.Fatalf("conformance findings = %#v, want passed", report.Findings)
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
