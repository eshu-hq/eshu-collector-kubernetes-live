// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"gopkg.in/yaml.v3"
)

// Publication-conformance proofs, split from proof_parity_test.go under
// the 500-line cap: the checked-in manifest and the schema and
// full-harness checks.

// proofManifest loads the checked-in manifest.yaml unmodified so conformance
// verifies its declared consumerContracts.reducer.phases directly.
func proofManifest() conformance.Manifest {
	raw, err := os.ReadFile("../manifest.yaml")
	if err != nil {
		panic("read ../manifest.yaml: " + err.Error())
	}
	var manifest conformance.Manifest
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		panic("parse ../manifest.yaml: " + err.Error())
	}
	return manifest
}

// coreRegistryReducerPhase maps each Kubernetes live fact kind to its exact
// reducer_domain from eshu-hq/eshu specs/fact-kind-registry.v1.yaml
// (families.kubernetes_live -> kubernetes_correlation; families.secrets_iam ->
// secrets_iam_trust_chain; Refs eshu-hq/eshu#13817).
func coreRegistryReducerPhase(kind string) string {
	if strings.HasPrefix(kind, "kubernetes_live.") {
		return "kubernetes_correlation"
	}
	return "secrets_iam_trust_chain"
}

// proofCoreFacts builds a test-local snapshot of core's fact-kind registry
// (eshu-hq/eshu specs/fact-kind-registry.v1.yaml) authorizing each emitted
// kind with its exact reducer_domain and fixturepack payload schema.
func proofCoreFacts(t *testing.T, manifest conformance.Manifest) (*conformance.CoreFactContext, map[string]json.RawMessage) {
	if t != nil {
		t.Helper()
	}

	authorizations := []conformance.CoreFactAuthorization{}
	schemas := map[string]json.RawMessage{}
	for _, family := range manifest.Spec.EmittedFacts {
		schema, ok := fixturepack.SchemaFor(family.Kind)
		if !ok {
			if t != nil {
				t.Fatalf("pinned fixture pack ships no schema for %q", family.Kind)
			}
			panic("pinned fixture pack ships no schema for " + family.Kind)
		}
		schemas[family.Kind] = schema
		emissions := []conformance.CoreFactEmission{{CollectorKind: CollectorKind, SchemaVersions: family.SchemaVersions}}
		authorizations = append(authorizations, conformance.CoreFactAuthorization{
			Kind:             family.Kind,
			Emissions:        emissions,
			ReducerPhases:    []string{coreRegistryReducerPhase(family.Kind)},
			PayloadSchemaRef: family.Kind,
		})
	}
	return &conformance.CoreFactContext{
		ComponentID:      manifest.Metadata.ID,
		ComponentVersion: manifest.Metadata.Version,
		Facts:            authorizations,
	}, schemas
}

// proofSnapshots collects both fixture scopes through the source
// and converts each to an SDK Result for one claim.
func proofSnapshots(t *testing.T) []sdkcollector.Result {
	t.Helper()

	source := proofSource()
	fencing := map[string]int64{"parity-full": 7, "parity-hostile": 9}
	var fixtures []sdkcollector.Result
	for {
		collected, ok, err := source.Next(context.Background())
		if err != nil {
			t.Fatalf("Next() error = %v", err)
		}
		if !ok {
			break
		}
		result, err := ToSDKResult(proofClaim(collected.Scope, collected.Generation, fencing[collected.Scope.Metadata["cluster_id"]]), collected)
		if err != nil {
			t.Fatalf("ToSDKResult() error = %v", err)
		}
		fixtures = append(fixtures, result)
	}
	if len(fixtures) != 2 {
		t.Fatalf("fixtures = %d, want 2 scopes", len(fixtures))
	}
	return fixtures
}

// proofK8sOnly returns the fixtures with only kubernetes_live.* facts kept.
func proofK8sOnly(fixtures []sdkcollector.Result) []sdkcollector.Result {
	out := make([]sdkcollector.Result, 0, len(fixtures))
	for _, fixture := range fixtures {
		kept := fixture
		kept.Facts = nil
		for _, fact := range fixture.Facts {
			if strings.HasPrefix(fact.Kind, "kubernetes_live.") {
				kept.Facts = append(kept.Facts, fact)
			}
		}
		out = append(out, kept)
	}
	return out
}

func proofK8sManifest() (conformance.Manifest, *conformance.CoreFactContext, map[string]json.RawMessage, []string) {
	manifest := proofManifest()
	allFamilies := manifest.Spec.EmittedFacts
	manifest.Spec.EmittedFacts = nil
	manifest.Spec.CollectorKinds = []string{CollectorKind}
	manifest.Spec.ConsumerContracts.Reducer.Phases = []string{"kubernetes_correlation"}
	for _, family := range allFamilies {
		if strings.HasPrefix(family.Kind, "kubernetes_live.") {
			manifest.Spec.EmittedFacts = append(manifest.Spec.EmittedFacts, family)
		}
	}
	coreFacts, schemas := proofCoreFacts(nil, manifest)
	reserved := make([]string, 0, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		reserved = append(reserved, family.Kind)
	}
	return manifest, coreFacts, schemas, reserved
}

// TestExtractedPayloadsPassConformance proves the kubernetes_live.* facts,
// including pod_template, satisfy the full SDK publication contract: the
// conformance harness (manifest, trusted coverage, payload schemas,
// claim/ref agreement, credential-free URIs) passes against the checked-in
// manifest and the collector's output.
func TestExtractedPayloadsPassConformance(t *testing.T) {
	t.Parallel()

	manifest, coreFacts, schemas, reserved := proofK8sManifest()
	fixtures := proofK8sOnly(proofSnapshots(t))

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
	if report.Summary.FixtureCount != 2 {
		t.Fatalf("FixtureCount = %d, want 2", report.Summary.FixtureCount)
	}
	if report.Summary.FactCount == 0 {
		t.Fatal("FactCount = 0, want every emitted fact validated")
	}
}

// TestExtractedPodTemplatePayloadsMatchPackSchemas proves the pod_template
// facts satisfy the JSON Schema shapes shipped by the pinned fixture pack.
func TestExtractedPodTemplatePayloadsMatchPackSchemas(t *testing.T) {
	t.Parallel()

	_, _, schemas, _ := proofK8sManifest()
	fixtures := proofK8sOnly(proofSnapshots(t))
	seen := 0
	for i, fixture := range fixtures {
		kept := fixture
		kept.Facts = nil
		for _, fact := range fixture.Facts {
			if fact.Kind == KubernetesPodTemplateFactKind {
				kept.Facts = append(kept.Facts, fact)
			}
		}
		if len(kept.Facts) == 0 {
			t.Fatalf("fixture[%d] carries no pod_template fact", i)
		}
		seen += len(kept.Facts)
		if err := conformance.ValidatePayloadSchemas(schemas, kept); err != nil {
			t.Fatalf("fixture[%d] payload schema: %v", i, err)
		}
	}
	if seen == 0 {
		t.Fatal("no pod_template fact validated")
	}
}

// TestExtractedPosturePayloadsMatchPackSchemas proves the full fixture results
// (including all posture fact kinds carrying redaction-safe allowlisted keys
// such as secret_ref_count, image_pull_secret_ref_count, automount_token, and
// projected_service_account_token) pass both conformance.Run(ModeFixture) and
// the pinned fixture pack payload schemas against the checked-in manifest.yaml.
func TestExtractedPosturePayloadsMatchPackSchemas(t *testing.T) {
	t.Parallel()

	manifest := proofManifest()
	coreFacts, schemas := proofCoreFacts(t, manifest)
	reserved := make([]string, 0, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		reserved = append(reserved, family.Kind)
	}
	fixtures := proofSnapshots(t)

	report := conformance.Run(conformance.Request{
		Manifest:          manifest,
		Fixtures:          fixtures,
		Mode:              conformance.ModeFixture,
		ReservedFactKinds: reserved,
		CoreFacts:         coreFacts,
		PayloadSchemas:    schemas,
	})
	if !report.OK() {
		t.Fatalf("full posture+k8s conformance findings = %#v, want passed", report.Findings)
	}
	if report.Summary.FixtureCount != len(fixtures) {
		t.Fatalf("FixtureCount = %d, want %d", report.Summary.FixtureCount, len(fixtures))
	}
	for i, fixture := range fixtures {
		if err := conformance.ValidatePayloadSchemas(schemas, fixture); err != nil {
			t.Fatalf("fixture[%d] payload schema: %v", i, err)
		}
	}
}
