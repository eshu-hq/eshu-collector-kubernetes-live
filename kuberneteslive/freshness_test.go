// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"context"
	"strings"
	"testing"
	"time"
)

func assertFreshnessHintFormat(t *testing.T, hint, wantPrefix string) {
	t.Helper()

	prefix, digest, ok := strings.Cut(hint, ":")
	if !ok {
		t.Fatalf("FreshnessHint = %q, want %q:<64-hex-sha256>", hint, wantPrefix)
	}
	if prefix != wantPrefix {
		t.Fatalf("FreshnessHint prefix = %q (full %q), want %q", prefix, hint, wantPrefix)
	}
	if len(digest) != 64 {
		t.Fatalf("FreshnessHint digest len = %d (full %q), want 64 hex chars", len(digest), hint)
	}
	for i := 0; i < len(digest); i++ {
		c := digest[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
		if !isHex {
			t.Fatalf("FreshnessHint digest %q contains non-lowercase-hex char %q at index %d", digest, c, i)
		}
	}
}

func freshnessFixtureClient(reversed bool) *fakeClient {
	nsPayments := ObjectMeta{
		Version: "v1", Resource: "namespaces", Name: "payments", UID: "uid-ns-payments",
		Labels: map[string]string{"environment": "prod", "tier": "critical"},
	}
	nsOrders := ObjectMeta{
		Version: "v1", Resource: "namespaces", Name: "orders", UID: "uid-ns-orders",
		Labels: map[string]string{"tier": "standard", "environment": "prod"},
	}

	svcCheckout := ServiceObject{
		Meta: ObjectMeta{
			Version: "v1", Resource: "services",
			Namespace: "payments", Name: "checkout-svc", UID: "uid-svc-checkout",
		},
		Selector: map[string]string{"app": "checkout", "tier": "api"},
	}
	svcBilling := ServiceObject{
		Meta: ObjectMeta{
			Version: "v1", Resource: "services",
			Namespace: "payments", Name: "billing-svc", UID: "uid-svc-billing",
		},
		Selector: map[string]string{"tier": "worker", "app": "billing"},
	}

	automountFalse := false
	automountTrue := true
	saCheckout := ServiceAccountObject{
		Meta: ObjectMeta{
			Version: "v1", Resource: "serviceaccounts",
			Namespace: "payments", Name: "checkout-sa", UID: "uid-sa-checkout",
			ResourceVersion: "101",
		},
		AnnotationKeys: []string{"z-ann", "eks.amazonaws.com/role-arn"},
		IRSAAnnotation: "arn:aws:iam::123456789012:role/checkout",
		AutomountToken: &automountFalse,
		SecretRefCount: 1,
	}
	saBilling := ServiceAccountObject{
		Meta: ObjectMeta{
			Version: "v1", Resource: "serviceaccounts",
			Namespace: "payments", Name: "billing-sa", UID: "uid-sa-billing",
			ResourceVersion: "102",
		},
		AnnotationKeys: []string{"a-ann", "b-ann"},
		AutomountToken: &automountTrue,
	}

	deployCheckout := WorkloadObject{
		Meta: ObjectMeta{
			APIGroup: "apps", Version: "v1", Resource: "deployments",
			Namespace: "payments", Name: "checkout", UID: "uid-deploy-checkout",
			Labels: map[string]string{"app": "checkout", "version": "v1"},
		},
		ServiceAccount: "checkout-sa",
		Selector:       map[string]string{"app": "checkout", "tier": "api"},
		Containers: []ContainerSummary{{
			Name: "app", Image: "ghcr.io/example/checkout:1.0.0",
			Ports: []int32{8443, 8080}, EnvKeys: []string{"PORT", "APP_ENV"},
		}},
	}
	deployBilling := WorkloadObject{
		Meta: ObjectMeta{
			APIGroup: "apps", Version: "v1", Resource: "deployments",
			Namespace: "payments", Name: "billing", UID: "uid-deploy-billing",
			Labels: map[string]string{"version": "v2", "app": "billing"},
		},
		ServiceAccount: "billing-sa",
		Selector:       map[string]string{"tier": "worker", "app": "billing"},
		Containers: []ContainerSummary{{
			Name: "worker", Image: "ghcr.io/example/billing:2.0.0",
			Ports: []int32{9090}, EnvKeys: []string{"QUEUE"},
		}},
	}

	podCheckout := WorkloadObject{
		Meta: ObjectMeta{
			Version: "v1", Resource: "pods",
			Namespace: "payments", Name: "checkout-pod-1", UID: "uid-pod-checkout",
			Labels:          map[string]string{"tier": "api", "app": "checkout"},
			OwnerReferences: []OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "checkout", UID: "uid-deploy-checkout"}},
		},
		ServiceAccount: "checkout-sa",
		Containers: []ContainerSummary{{
			Name:                "app",
			Image:               "ghcr.io/example/checkout:1.0.0",
			ResolvedImageDigest: "ghcr.io/example/checkout@sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		}},
	}
	podBilling := WorkloadObject{
		Meta: ObjectMeta{
			Version: "v1", Resource: "pods",
			Namespace: "payments", Name: "billing-pod-1", UID: "uid-pod-billing",
			Labels:          map[string]string{"app": "billing", "tier": "worker"},
			OwnerReferences: []OwnerReference{{APIVersion: "apps/v1", Kind: "Deployment", Name: "billing", UID: "uid-deploy-billing"}},
		},
		ServiceAccount: "billing-sa",
		Containers: []ContainerSummary{{
			Name:  "worker",
			Image: "ghcr.io/example/billing:2.0.0",
		}},
	}

	ingressCheckout := IngressObject{
		Meta: ObjectMeta{
			APIGroup: "networking.k8s.io", Version: "v1", Resource: "ingresses",
			Namespace: "payments", Name: "checkout-ing", UID: "uid-ing-checkout",
		},
		BackendServices: []string{"checkout-svc"},
	}
	ingressBilling := IngressObject{
		Meta: ObjectMeta{
			APIGroup: "networking.k8s.io", Version: "v1", Resource: "ingresses",
			Namespace: "payments", Name: "billing-ing", UID: "uid-ing-billing",
		},
		BackendServices: []string{"billing-svc"},
	}

	namespaces := []ObjectMeta{nsPayments, nsOrders}
	services := []ServiceObject{svcCheckout, svcBilling}
	serviceAccounts := []ServiceAccountObject{saCheckout, saBilling}
	deployments := []WorkloadObject{deployCheckout, deployBilling}
	pods := []WorkloadObject{podCheckout, podBilling}
	ingresses := []IngressObject{ingressCheckout, ingressBilling}

	if reversed {
		namespaces = []ObjectMeta{nsOrders, nsPayments}
		services = []ServiceObject{svcBilling, svcCheckout}
		serviceAccounts = []ServiceAccountObject{saBilling, saCheckout}
		deployments = []WorkloadObject{deployBilling, deployCheckout}
		pods = []WorkloadObject{podBilling, podCheckout}
		ingresses = []IngressObject{ingressBilling, ingressCheckout}
		// Reverse unsorted container ports/env keys too to confirm normalization.
		deployments[1].Containers[0].Ports = []int32{8080, 8443}
		deployments[1].Containers[0].EnvKeys = []string{"APP_ENV", "PORT"}
		serviceAccounts[1].AnnotationKeys = []string{"eks.amazonaws.com/role-arn", "z-ann"}
	}

	return &fakeClient{
		namespaces:      ListResult[ObjectMeta]{Items: namespaces},
		services:        ListResult[ServiceObject]{Items: services},
		serviceAccounts: ListResult[ServiceAccountObject]{Items: serviceAccounts},
		deployments:     ListResult[WorkloadObject]{Items: deployments},
		pods:            ListResult[WorkloadObject]{Items: pods},
		ingresses:       ListResult[IngressObject]{Items: ingresses},
	}
}

func collectOnce(t *testing.T, client Client, observedAt time.Time, fencingToken int64) CollectedSnapshot {
	t.Helper()

	src := &Source{
		Config: Config{
			CollectorInstanceID: "k8s-freshness-test",
			Clusters: []ClusterTarget{{
				ClusterID:    "cluster-freshness-1",
				FencingToken: fencingToken,
				SourceURI:    "https://api.cluster-freshness-1.example.test",
			}},
		},
		ClientFactory: factoryFor(client),
		Clock:         func() time.Time { return observedAt },
	}
	snap, ok, err := src.Next(context.Background())
	if err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	if !ok {
		t.Fatal("Next() ok = false, want true")
	}
	return snap
}

func TestFreshnessHintIdenticalRegardlessOfAPIListOrderAndTimestamps(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(30 * time.Minute)

	first := collectOnce(t, freshnessFixtureClient(false), t1, 1)
	second := collectOnce(t, freshnessFixtureClient(true), t2, 2)

	assertFreshnessHintFormat(t, first.Generation.FreshnessHint, "complete")
	assertFreshnessHintFormat(t, second.Generation.FreshnessHint, "complete")

	if first.Generation.GenerationID == second.Generation.GenerationID {
		t.Fatalf("expected distinct generation IDs across timestamps, both = %q", first.Generation.GenerationID)
	}
	if first.Generation.FreshnessHint != second.Generation.FreshnessHint {
		t.Fatalf("FreshnessHint changed across identical observations with reversed list order and different clock: %q != %q",
			first.Generation.FreshnessHint, second.Generation.FreshnessHint)
	}

	// Verify SDK result propagates the exact digest FreshnessHint.
	result, err := ToSDKResult(proofClaim(first.Scope, first.Generation, 1), first)
	if err != nil {
		t.Fatalf("ToSDKResult() error = %v", err)
	}
	if result.Generation.FreshnessHint != first.Generation.FreshnessHint {
		t.Fatalf("SDK Generation.FreshnessHint = %q, want %q",
			result.Generation.FreshnessHint, first.Generation.FreshnessHint)
	}
}

func TestFreshnessHintPartialStableAcrossTimestampsAndOrder(t *testing.T) {
	t.Parallel()

	t1 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(45 * time.Minute)

	c1 := freshnessFixtureClient(false)
	c1.roles = ListResult[RBACRoleObject]{Partial: true, Reason: WarningForbiddenResource}
	c1.clusterRoles = ListResult[RBACRoleObject]{Partial: true, Reason: WarningForbiddenResource}

	c2 := freshnessFixtureClient(true)
	c2.roles = ListResult[RBACRoleObject]{Partial: true, Reason: WarningForbiddenResource}
	c2.clusterRoles = ListResult[RBACRoleObject]{Partial: true, Reason: WarningForbiddenResource}

	first := collectOnce(t, c1, t1, 1)
	second := collectOnce(t, c2, t2, 2)

	assertFreshnessHintFormat(t, first.Generation.FreshnessHint, "partial")
	assertFreshnessHintFormat(t, second.Generation.FreshnessHint, "partial")

	if first.Generation.FreshnessHint != second.Generation.FreshnessHint {
		t.Fatalf("partial FreshnessHint drifted across timestamps/order: %q != %q",
			first.Generation.FreshnessHint, second.Generation.FreshnessHint)
	}

	// Clearing one forbidden scope must yield a different partial digest.
	c3 := freshnessFixtureClient(false)
	c3.roles = ListResult[RBACRoleObject]{Partial: true, Reason: WarningForbiddenResource}
	third := collectOnce(t, c3, t2, 3)
	assertFreshnessHintFormat(t, third.Generation.FreshnessHint, "partial")
	if third.Generation.FreshnessHint == first.Generation.FreshnessHint {
		t.Fatalf("clearing one partial warning scope did not change FreshnessHint (%q)", third.Generation.FreshnessHint)
	}
}

func TestFreshnessHintChangesOnClusterMutations(t *testing.T) {
	t.Parallel()

	fixed := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	base := collectOnce(t, freshnessFixtureClient(false), fixed, 1)
	assertFreshnessHintFormat(t, base.Generation.FreshnessHint, "complete")

	cases := map[string]struct {
		mutate     func(*fakeClient)
		wantPrefix string
	}{
		"pod image modified": {
			mutate: func(c *fakeClient) {
				c.pods.Items[0].Containers[0].Image = "ghcr.io/example/checkout:1.0.1"
			},
			wantPrefix: "complete",
		},
		"pod resolved image digest modified": {
			mutate: func(c *fakeClient) {
				c.pods.Items[0].Containers[0].ResolvedImageDigest = "ghcr.io/example/checkout@sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
			},
			wantPrefix: "complete",
		},
		"namespace added": {
			mutate: func(c *fakeClient) {
				c.namespaces.Items = append(c.namespaces.Items, ObjectMeta{
					Version: "v1", Resource: "namespaces", Name: "analytics", UID: "uid-ns-analytics",
				})
			},
			wantPrefix: "complete",
		},
		"namespace label modified": {
			mutate: func(c *fakeClient) {
				c.namespaces.Items[0].Labels["environment"] = "staging"
			},
			wantPrefix: "complete",
		},
		"workload service account modified": {
			mutate: func(c *fakeClient) {
				c.pods.Items[0].ServiceAccount = "billing-sa"
			},
			wantPrefix: "complete",
		},
		"service account object posture modified": {
			mutate: func(c *fakeClient) {
				c.serviceAccounts.Items[0].IRSAAnnotation = "arn:aws:iam::123456789012:role/checkout-v2"
			},
			wantPrefix: "complete",
		},
		"coverage degrades to partial": {
			mutate: func(c *fakeClient) {
				c.roles = ListResult[RBACRoleObject]{Partial: true, Reason: WarningForbiddenResource}
			},
			wantPrefix: "partial",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			client := freshnessFixtureClient(false)
			tc.mutate(client)
			mutated := collectOnce(t, client, fixed, 1)
			assertFreshnessHintFormat(t, mutated.Generation.FreshnessHint, tc.wantPrefix)
			if mutated.Generation.FreshnessHint == base.Generation.FreshnessHint {
				t.Fatalf("FreshnessHint did not change after %s: both = %q", name, mutated.Generation.FreshnessHint)
			}
		})
	}
}

func TestFreshnessHintCassetteReplayOrderIndependent(t *testing.T) {
	t.Parallel()

	file, err := LoadFile("testdata/replay-single-cluster.json")
	if err != nil {
		t.Fatalf("LoadFile() error = %v", err)
	}
	first, err := ReplayClaimedScope(file, "kubernetes_live:replay-single")
	if err != nil {
		t.Fatalf("ReplayClaimedScope() error = %v", err)
	}
	assertFreshnessHintFormat(t, first.Generation.FreshnessHint, "complete")

	// Reverse the fact order in the cassette scope and verify the digest stays identical.
	reversed := file
	reversed.Scopes = append([]Scope(nil), file.Scopes...)
	facts := append([]Fact(nil), file.Scopes[0].Facts...)
	for i, j := 0, len(facts)-1; i < j; i, j = i+1, j-1 {
		facts[i], facts[j] = facts[j], facts[i]
	}
	reversed.Scopes[0].Facts = facts

	second, err := ReplayClaimedScope(reversed, "kubernetes_live:replay-single")
	if err != nil {
		t.Fatalf("ReplayClaimedScope(reversed) error = %v", err)
	}
	if first.Generation.FreshnessHint != second.Generation.FreshnessHint {
		t.Fatalf("cassette FreshnessHint differed under reversed fact order: %q != %q",
			first.Generation.FreshnessHint, second.Generation.FreshnessHint)
	}
}

func TestFreshnessHintEmptyAndErrorPaths(t *testing.T) {
	t.Parallel()

	completeEmpty, err := snapshotFreshnessHint(false, nil)
	if err != nil {
		t.Fatalf("snapshotFreshnessHint(complete, nil) error = %v", err)
	}
	partialEmpty, err := snapshotFreshnessHint(true, nil)
	if err != nil {
		t.Fatalf("snapshotFreshnessHint(partial, nil) error = %v", err)
	}
	assertFreshnessHintFormat(t, completeEmpty, "complete")
	assertFreshnessHintFormat(t, partialEmpty, "partial")
	if completeEmpty == partialEmpty {
		t.Fatalf("empty complete and partial hints collided: %q", completeEmpty)
	}

	if _, err := snapshotFreshnessHint(false, []Envelope{{
		FactKind:      KubernetesPodTemplateFactKind,
		SchemaVersion: KubernetesPodTemplateSchemaVersion,
		StableFactKey: "k1",
		Payload:       map[string]any{"unmarshalable": func() {}},
	}}); err == nil {
		t.Fatal("snapshotFreshnessHint(unmarshalable payload) error = nil, want marshal error")
	}
}
