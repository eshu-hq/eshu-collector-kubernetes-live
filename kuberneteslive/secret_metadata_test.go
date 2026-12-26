// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"context"
	"errors"
	"strings"
	"testing"

	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
)

// TestSecretObjectIDIsPinnedAndUIDFree pins the Secret object_id derivation:
// a fixed ""/v1/secrets resource keyed on (cluster, namespace, name) with no
// UID, so an inferred and a future live observation share one ID.
func TestSecretObjectIDIsPinnedAndUIDFree(t *testing.T) {
	t.Parallel()

	const want = "d868386f6e22c2499c979db94ac83c632326667a530ef9034982528859a22ebf"
	if got := SecretObjectID("prod-east", "shop", "db-creds"); got != want {
		t.Fatalf("SecretObjectID = %q, want pinned %q", got, want)
	}
	independent := stableID("KubernetesLiveObject", map[string]any{
		"api_group": "", "cluster": "prod-east", "name": "db-creds", "namespace": "shop",
		"resource": "secrets", "uid": "", "version": "v1",
	})
	if independent != want {
		t.Fatalf("independent derivation = %q, want %q", independent, want)
	}
	for name, other := range map[string]string{
		"cluster":   SecretObjectID("prod-west", "shop", "db-creds"),
		"namespace": SecretObjectID("prod-east", "ops", "db-creds"),
		"name":      SecretObjectID("prod-east", "shop", "db-other"),
	} {
		if other == want {
			t.Errorf("changing %s did not change the object_id", name)
		}
	}
}

func TestInferredSecretMetadataFromWorkloadsAndIngressTLS(t *testing.T) {
	t.Parallel()

	// Workload and Ingress references only; optional_crds_test.go covers the
	// ExternalSecret and SecretProviderClass targets.
	client := coreObjectsClient()
	client.optional = OptionalResources{}
	envelopes := collectCore(t, client).Envelopes
	secrets := envelopesOfKind(envelopes, KubernetesSecretMetadataFactKind)
	byName := map[string]map[string]any{}
	for _, envelope := range secrets {
		payload := onlyPayload(t, []Envelope{envelope}, KubernetesSecretMetadataFactKind)
		byName[payload["name"].(string)] = payload
		if envelope.StableFactKey != payload["object_id"] {
			t.Errorf("stable key %q != object_id %v", envelope.StableFactKey, payload["object_id"])
		}
	}
	if len(byName) != 3 || len(secrets) != 3 {
		t.Fatalf("secret_metadata names = %v (facts %d), want db-creds, pull-secret, shop-tls once each", byName, len(secrets))
	}
	podID := ObjectIdentity{ClusterID: "cluster-freshness-1", Version: "v1", Resource: "pods", Namespace: "shop", Name: "web-1", UID: "uid-pod"}.ObjectID()
	deployID := ObjectIdentity{ClusterID: "cluster-freshness-1", APIGroup: "apps", Version: "v1", Resource: "deployments", Namespace: "shop", Name: "web", UID: "uid-deploy"}.ObjectID()
	ingressID := ObjectIdentity{ClusterID: "cluster-freshness-1", APIGroup: "networking.k8s.io", Version: "v1", Resource: "ingresses", Namespace: "shop", Name: "web", UID: "uid-ing"}.ObjectID()
	db := byName["db-creds"]
	wantField(t, db, "referenced_by_object_ids", sortedUniqueStrings([]string{podID, deployID}))
	wantField(t, db, "observation_source", kuberneteslivev1.SecretObservationSourceInferredRef)
	wantField(t, db, "object_id", SecretObjectID("cluster-freshness-1", "shop", "db-creds"))
	wantField(t, db, "group_version_resource", "core/v1/secrets")
	wantField(t, byName["shop-tls"], "referenced_by_object_ids", []string{ingressID})
	for name, payload := range byName {
		for _, absent := range []string{"uid", "secret_type", "data_keys", "immutable", "labels"} {
			if _, ok := payload[absent]; ok {
				t.Errorf("inferred secret %q carries %q; inferred rows must leave live fields absent", name, absent)
			}
		}
	}
	if secrets[0].StableFactKey > secrets[1].StableFactKey || secrets[1].StableFactKey > secrets[2].StableFactKey {
		t.Error("secret_metadata facts are not emitted in object_id order")
	}
}

// recordingProvider is a swapped-in provider: it records the references it
// receives and reports live-metadata records.
type recordingProvider struct {
	refs []SecretReference
	err  error
}

func (p *recordingProvider) SecretMetadata(_ context.Context, _ ClusterTarget, refs []SecretReference) ([]SecretMetadataRecord, error) {
	p.refs = append([]SecretReference(nil), refs...)
	if p.err != nil {
		return nil, p.err
	}
	immutable := true
	return []SecretMetadataRecord{{
		Namespace: "shop", Name: "db-creds", UID: "uid-secret",
		ObservationSource: kuberneteslivev1.SecretObservationSourceLiveMetadata,
		SecretType:        "Opaque", DataKeys: []string{"password", "username"}, Immutable: &immutable,
		ReferencedByObjectIDs: []string{"b", "a"},
	}}, nil
}

func TestSecretMetadataProviderSwapKeepsSchemaAndObjectID(t *testing.T) {
	t.Parallel()

	provider := &recordingProvider{}
	source := portedNewSource(coreObjectsClient())
	source.SecretMetadata = provider
	snapshot, ok, err := source.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next() = ok %v, err %v", ok, err)
	}
	if len(provider.refs) != 8 {
		t.Fatalf("provider saw %d refs, want 8 (2 deployment, 2 pod, 1 ingress TLS, 3 external-secret targets)", len(provider.refs))
	}
	payload := onlyPayload(t, snapshot.Envelopes, KubernetesSecretMetadataFactKind)
	wantField(t, payload, "object_id", SecretObjectID("prod-us-east-1", "shop", "db-creds"))
	wantField(t, payload, "observation_source", "live_metadata")
	wantField(t, payload, "uid", "uid-secret")
	wantField(t, payload, "secret_type", "Opaque")
	wantField(t, payload, "data_keys", []string{"password", "username"})
	wantField(t, payload, "referenced_by_object_ids", []string{"a", "b"})
}

// duplicateProvider reports the same Secret more than once, as a custom
// provider merging several sources might: an inferred row and a live row for
// shop/db-creds (one with padded names) with disjoint referencing IDs.
type duplicateProvider struct{}

func (duplicateProvider) SecretMetadata(context.Context, ClusterTarget, []SecretReference) ([]SecretMetadataRecord, error) {
	return []SecretMetadataRecord{
		{Namespace: "shop", Name: "db-creds", ObservationSource: kuberneteslivev1.SecretObservationSourceInferredRef, ReferencedByObjectIDs: []string{"c", "a"}},
		{Namespace: " shop ", Name: "db-creds ", UID: "uid-secret", ObservationSource: kuberneteslivev1.SecretObservationSourceLiveMetadata, SecretType: "Opaque", ReferencedByObjectIDs: []string{"b", "a"}},
	}, nil
}

func TestSecretMetadataDeduplicatesProviderRecords(t *testing.T) {
	t.Parallel()

	source := portedNewSource(coreObjectsClient())
	source.SecretMetadata = duplicateProvider{}
	snapshot, ok, err := source.Next(context.Background())
	if err != nil || !ok {
		t.Fatalf("Next() = ok %v, err %v", ok, err)
	}
	payload := onlyPayload(t, snapshot.Envelopes, KubernetesSecretMetadataFactKind)
	wantField(t, payload, "referenced_by_object_ids", []string{"a", "b", "c"})
	wantField(t, payload, "observation_source", "live_metadata")
	wantField(t, payload, "uid", "uid-secret")
	wantField(t, payload, "secret_type", "Opaque")
}

func TestBlankSecretReferenceNamesNeverReachTheProvider(t *testing.T) {
	t.Parallel()

	client := coreObjectsClient()
	client.pods.Items[0].SecretRefs = append(client.pods.Items[0].SecretRefs, "", "   ")
	provider := &recordingProvider{}
	source := portedNewSource(client)
	source.SecretMetadata = provider
	if _, _, err := source.Next(context.Background()); err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	if len(provider.refs) != 8 {
		t.Fatalf("provider saw %d refs (%+v), want 8 with blank names skipped", len(provider.refs), provider.refs)
	}
	for _, ref := range provider.refs {
		if strings.TrimSpace(ref.Name) == "" {
			t.Fatalf("provider received a blank Secret reference: %+v", ref)
		}
	}
}

func TestSecretMetadataProviderErrorFailsTheSnapshot(t *testing.T) {
	t.Parallel()

	source := portedNewSource(coreObjectsClient())
	source.SecretMetadata = &recordingProvider{err: errors.New("boom")}
	if _, _, err := source.Next(context.Background()); err == nil {
		t.Fatal("Next() error = nil, want the provider failure surfaced, not swallowed")
	}
}

func TestNewSecretMetadataEnvelopeRejectsInvalidRecords(t *testing.T) {
	t.Parallel()

	fc := ObjectFactContext{ClusterID: "c", GenerationID: "g", CollectorInstanceID: "i"}
	valid := SecretMetadataRecord{Namespace: "ns", Name: "s", ObservationSource: kuberneteslivev1.SecretObservationSourceInferredRef}
	if _, err := NewSecretMetadataEnvelope(fc, valid); err != nil {
		t.Fatalf("valid record error = %v", err)
	}
	for name, mutate := range map[string]func(*SecretMetadataRecord, *ObjectFactContext){
		"blank name":      func(r *SecretMetadataRecord, _ *ObjectFactContext) { r.Name = " " },
		"blank namespace": func(r *SecretMetadataRecord, _ *ObjectFactContext) { r.Namespace = "" },
		"bad source":      func(r *SecretMetadataRecord, _ *ObjectFactContext) { r.ObservationSource = "guessed" },
		"blank cluster":   func(_ *SecretMetadataRecord, c *ObjectFactContext) { c.ClusterID = "" },
		"blank instance":  func(_ *SecretMetadataRecord, c *ObjectFactContext) { c.CollectorInstanceID = "" },
	} {
		record, ctx := valid, fc
		mutate(&record, &ctx)
		if _, err := NewSecretMetadataEnvelope(ctx, record); err == nil {
			t.Errorf("%s: error = nil, want rejection", name)
		}
	}
}

// TestSecretMetadataKeysNeverCollideOnSlash proves (namespace, name) pairs
// whose "namespace/name" joins are equal stay distinct Secrets in both the
// inferred provider and the provider-record merge.
func TestSecretMetadataKeysNeverCollideOnSlash(t *testing.T) {
	t.Parallel()

	records, err := InferredSecretMetadataProvider{}.SecretMetadata(context.Background(), ClusterTarget{}, []SecretReference{
		{Namespace: "a/b", Name: "c", ReferencedByObjectID: "x"},
		{Namespace: "a", Name: "b/c", ReferencedByObjectID: "y"},
	})
	if err != nil {
		t.Fatalf("SecretMetadata() error = %v", err)
	}
	if len(records) != 2 || records[0].Namespace != "a" || records[1].Namespace != "a/b" {
		t.Fatalf("inferred records = %+v, want two in (namespace, name) order", records)
	}
	merged := mergeSecretMetadataRecords([]SecretMetadataRecord{
		{Namespace: "a/b", Name: "c", ReferencedByObjectIDs: []string{"x"}},
		{Namespace: "a", Name: "b/c", ReferencedByObjectIDs: []string{"y"}},
	})
	if len(merged) != 2 {
		t.Fatalf("merged = %+v, want two distinct Secrets", merged)
	}
}

func TestInferredProviderSkipsBlankReferences(t *testing.T) {
	t.Parallel()

	records, err := InferredSecretMetadataProvider{}.SecretMetadata(context.Background(), ClusterTarget{}, []SecretReference{
		{Namespace: "ns", Name: "", ReferencedByObjectID: "x"},
		{Namespace: "", Name: "s", ReferencedByObjectID: "x"},
		{Namespace: "ns", Name: "b", ReferencedByObjectID: "y"},
		{Namespace: "ns", Name: "a", ReferencedByObjectID: "z"},
		{Namespace: "ns", Name: "a", ReferencedByObjectID: "z"},
	})
	if err != nil {
		t.Fatalf("SecretMetadata() error = %v", err)
	}
	if len(records) != 2 || records[0].Name != "a" || records[1].Name != "b" || len(records[0].ReferencedByObjectIDs) != 1 {
		t.Fatalf("records = %+v, want a then b, deduplicated", records)
	}
}
