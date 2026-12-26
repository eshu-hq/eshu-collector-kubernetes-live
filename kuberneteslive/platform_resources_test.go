// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
)

const platformCanary = "CANARY_PLATFORM_SECRET_VALUE"

func platformFactContext() ObjectFactContext {
	return ObjectFactContext{
		ClusterID: "ops-qa-1", GenerationID: "gen-1", CollectorInstanceID: "k8s-prod",
		FencingToken: 7, ObservedAt: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC), SourceURI: "https://kubernetes.default.svc",
	}
}

func platformMeta(group, version, resource, namespace, name string) ObjectMeta {
	return ObjectMeta{
		APIGroup: group, Version: version, Resource: resource, Namespace: namespace, Name: name,
		UID: "uid-" + name, Labels: map[string]string{"app": name, "secrets-store.csi.k8s.io/used": "true"},
	}
}

func buildPlatform(t *testing.T, object PlatformResourceObject) (Envelope, kuberneteslivev1.PlatformResource, string) {
	t.Helper()
	envelope, err := NewPlatformResourceEnvelope(platformFactContext(), object)
	if err != nil {
		t.Fatalf("NewPlatformResourceEnvelope() error = %v", err)
	}
	raw, err := json.Marshal(envelope.Payload)
	if err != nil {
		t.Fatal(err)
	}
	var decoded kuberneteslivev1.PlatformResource
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	return envelope, decoded, string(raw)
}

func TestPlatformResourceFactKindIsRegistered(t *testing.T) {
	t.Parallel()

	if KubernetesPlatformResourceFactKind != "kubernetes_live.platform_resource" {
		t.Fatalf("kind = %q", KubernetesPlatformResourceFactKind)
	}
	if KubernetesPlatformResourceSchemaVersion != "1.0.0" {
		t.Fatalf("schema = %q, want 1.0.0", KubernetesPlatformResourceSchemaVersion)
	}
	found := false
	for _, kind := range KubernetesOptionalCRDFactKinds() {
		found = found || kind == KubernetesPlatformResourceFactKind
	}
	if !found {
		t.Fatalf("KubernetesOptionalCRDFactKinds() = %v, missing platform_resource", KubernetesOptionalCRDFactKinds())
	}
	if _, err := sdkfactschema.EncodeKubernetesLivePlatformResource(kuberneteslivev1.PlatformResource{}); err != nil {
		t.Fatalf("sdk encoder unavailable: %v", err)
	}
}

func TestPlatformResourceEnvelopeArgoCDAppProject(t *testing.T) {
	t.Parallel()

	destinations, roles, whitelist := int32(3), int32(2), int32(1)
	envelope, payload, raw := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("argoproj.io", "v1alpha1", "appprojects", "argocd", "payments"),
		Family: PlatformFamilyArgoCD, Kind: "AppProject",
		Conditions: []ConditionSummary{{Type: "Ready", Status: "True", Reason: "Synced"}},
		ArgoCD: &PlatformArgoCDSummary{
			SourceRepos: []string{
				"https://bot:" + platformCanary + "@github.com/org/repo.git?token=" + platformCanary,
				"https://github.com/org/*", "*", "https://github.com/org/*",
			},
			DestinationCount: &destinations, RoleCount: &roles, ClusterResourceWhitelistCount: &whitelist,
		},
	})
	if envelope.FactKind != KubernetesPlatformResourceFactKind || envelope.SchemaVersion != "1.0.0" {
		t.Fatalf("envelope kind/schema = %q/%q", envelope.FactKind, envelope.SchemaVersion)
	}
	if payload.GroupVersionResource != "argoproj.io/v1alpha1/appprojects" || payload.Family != "argocd" || payload.Kind != "AppProject" {
		t.Fatalf("identity = %+v", payload)
	}
	if payload.ArgoCD == nil {
		t.Fatal("argocd summary missing")
	}
	wantRepos := []string{"*", "https://github.com/org/*", "https://github.com/org/repo.git"}
	if strings.Join(payload.ArgoCD.SourceRepos, "|") != strings.Join(wantRepos, "|") {
		t.Fatalf("source_repos = %v, want %v (credentials stripped, globs intact, sorted, deduped)", payload.ArgoCD.SourceRepos, wantRepos)
	}
	if *payload.ArgoCD.DestinationCount != 3 || *payload.ArgoCD.RoleCount != 2 || *payload.ArgoCD.ClusterResourceWhitelistCount != 1 {
		t.Fatalf("counts = %+v", payload.ArgoCD)
	}
	if _, leaked := payload.Labels["secrets-store.csi.k8s.io/used"]; leaked || payload.Labels["app"] != "payments" {
		t.Fatalf("labels = %v, want sensitive-shaped key dropped and app kept", payload.Labels)
	}
	if len(payload.Conditions) != 1 || *payload.Conditions[0].Reason != "Synced" {
		t.Fatalf("conditions = %+v", payload.Conditions)
	}
	if strings.Contains(raw, platformCanary) {
		t.Fatalf("payload leaked the canary: %s", raw)
	}
}

func TestPlatformResourceEnvelopeCrossplaneConfiguration(t *testing.T) {
	t.Parallel()

	digest := "xpkg.upbound.io/acme/platform-config@sha256:" + strings.Repeat("a", 64)
	_, payload, _ := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("pkg.crossplane.io", "v1", "configurations", "", "platform"),
		Family: PlatformFamilyCrossplane, Kind: "Configuration",
		Crossplane: &PlatformCrossplaneSummary{PackageRef: digest},
	})
	if payload.Kind != "Configuration" || payload.Crossplane == nil || *payload.Crossplane.PackageRef != digest {
		t.Fatalf("digest package ref must stay verbatim, got %+v", payload.Crossplane)
	}

	_, payload, raw := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("pkg.crossplane.io", "v1", "configurations", "", "mirror"),
		Family: PlatformFamilyCrossplane, Kind: "Configuration",
		Crossplane: &PlatformCrossplaneSummary{PackageRef: "https://bot:" + platformCanary + "@registry.example.test/pkg:v1?token=" + platformCanary},
	})
	if strings.Contains(raw, platformCanary) || *payload.Crossplane.PackageRef != "https://registry.example.test/pkg:v1" {
		t.Fatalf("package_ref = %q, want URL credentials and query stripped (raw=%s)", *payload.Crossplane.PackageRef, raw)
	}
}

func TestPlatformResourceEnvelopeProviderConfigCarriesSecretNameOnly(t *testing.T) {
	t.Parallel()

	_, payload, raw := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("aws.upbound.io", "v1beta1", "providerconfigs", "", "default"),
		Family: PlatformFamilyCrossplane, Kind: "ProviderConfig",
		Crossplane: &PlatformCrossplaneSummary{CredentialSecretName: "aws-creds"},
	})
	if payload.Kind != "ProviderConfig" || payload.Crossplane == nil || *payload.Crossplane.CredentialSecretName != "aws-creds" {
		t.Fatalf("credential_secret_name = %+v", payload.Crossplane)
	}
	if !strings.Contains(raw, `"credential_secret_name":"aws-creds"`) {
		t.Fatalf("raw payload = %s", raw)
	}
}

func TestPlatformResourceEnvelopeDynamicClaimAndComposite(t *testing.T) {
	t.Parallel()

	_, claim, _ := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("platform.acme.io", "v1alpha1", "databases", "shop", "orders-db"),
		Family: PlatformFamilyCrossplane, Kind: "Database",
		Crossplane: &PlatformCrossplaneSummary{CompositeRefName: "orders-db-x7k2p", ProviderRefName: "default"},
	})
	if claim.Kind != "Database" || *claim.Crossplane.CompositeRefName != "orders-db-x7k2p" || *claim.Crossplane.ProviderRefName != "default" {
		t.Fatalf("claim = %+v / %+v", claim, claim.Crossplane)
	}
	_, composite, _ := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("platform.acme.io", "v1alpha1", "xdatabases", "", "orders-db-x7k2p"),
		Family: PlatformFamilyCrossplane, Kind: "XDatabase",
		Crossplane: &PlatformCrossplaneSummary{ClaimRefName: "orders-db"},
	})
	if composite.Kind != "XDatabase" || *composite.Crossplane.ClaimRefName != "orders-db" {
		t.Fatalf("composite = %+v / %+v", composite, composite.Crossplane)
	}
}

func TestPlatformResourceEnvelopeKarpenterAndGrafana(t *testing.T) {
	t.Parallel()

	_, pool, _ := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("karpenter.sh", "v1", "nodepools", "", "general"),
		Family: PlatformFamilyKarpenter, Kind: "NodePool",
		Karpenter: &PlatformKarpenterSummary{
			NodeClassRef: "default", RequirementKeys: []string{"topology.kubernetes.io/zone", "karpenter.sh/capacity-type", "karpenter.sh/capacity-type"},
			LimitKeys: []string{"memory", "cpu"}, DisruptionPolicy: "WhenEmptyOrUnderutilized",
		},
	})
	if pool.Karpenter == nil || *pool.Karpenter.NodeClassRef != "default" || *pool.Karpenter.DisruptionPolicy != "WhenEmptyOrUnderutilized" {
		t.Fatalf("nodepool = %+v", pool.Karpenter)
	}
	if strings.Join(pool.Karpenter.RequirementKeys, ",") != "karpenter.sh/capacity-type,topology.kubernetes.io/zone" ||
		strings.Join(pool.Karpenter.LimitKeys, ",") != "cpu,memory" {
		t.Fatalf("keys not sorted/deduped: %+v", pool.Karpenter)
	}
	_, class, _ := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("karpenter.k8s.aws", "v1", "ec2nodeclasses", "", "default"),
		Family: PlatformFamilyKarpenter, Kind: "EC2NodeClass",
		Karpenter: &PlatformKarpenterSummary{AMISelectorAlias: "al2023@latest", RoleName: "KarpenterNodeRole"},
	})
	if class.Kind != "EC2NodeClass" || *class.Karpenter.RoleName != "KarpenterNodeRole" {
		t.Fatalf("ec2nodeclass = %+v", class.Karpenter)
	}
	_, dash, _ := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("grafana.integreatly.org", "v1beta1", "grafanadashboards", "monitoring", "latency"),
		Family: PlatformFamilyGrafana, Kind: "GrafanaDashboard",
		Grafana: &PlatformGrafanaSummary{
			DashboardUID: "abc123", FolderRef: "platform",
			InstanceSelectorLabels: map[string]string{"dashboards": "grafana", "api_token": platformCanary},
		},
	})
	if dash.Kind != "GrafanaDashboard" || *dash.Grafana.DashboardUID != "abc123" || *dash.Grafana.FolderRef != "platform" {
		t.Fatalf("dashboard = %+v", dash.Grafana)
	}
	if _, leaked := dash.Grafana.InstanceSelectorLabels["api_token"]; leaked || dash.Grafana.InstanceSelectorLabels["dashboards"] != "grafana" {
		t.Fatalf("instance selector labels = %v, want sensitive-shaped key dropped", dash.Grafana.InstanceSelectorLabels)
	}
}

// TestPlatformResourceEnvelopeForcesStaticKind proves the seven static GVRs
// carry the reducer's authoritative Kind whatever the caller supplied.
func TestPlatformResourceEnvelopeForcesStaticKind(t *testing.T) {
	t.Parallel()

	_, payload, _ := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("karpenter.sh", "v1", "nodepools", "", "general"),
		Family: PlatformFamilyKarpenter, Kind: "wrong-kind",
	})
	if payload.Kind != "NodePool" {
		t.Fatalf("kind = %q, want NodePool derived from the GVR", payload.Kind)
	}
}

func TestPlatformResourceEnvelopeRejectsWhatTheReducerQuarantines(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		meta   ObjectMeta
		family string
		kind   string
	}{
		{"family mismatch", platformMeta("karpenter.sh", "v1", "nodepools", "", "x"), PlatformFamilyArgoCD, "NodePool"},
		{"wrong group for static resource", platformMeta("evil.example.test", "v1", "nodepools", "", "x"), PlatformFamilyKarpenter, "NodePool"},
		{"core secrets under a custom group", platformMeta("platform.acme.io", "v1", "secrets", "ns", "x"), PlatformFamilyCrossplane, "Secret"},
		{"built-in group", platformMeta("rbac.authorization.k8s.io", "v1", "widgets", "", "x"), PlatformFamilyCrossplane, "Widget"},
		{"single-label group", platformMeta("apps", "v1", "widgets", "", "x"), PlatformFamilyCrossplane, "Widget"},
		{"invalid dynamic kind", platformMeta("platform.acme.io", "v1", "widgets", "", "x"), PlatformFamilyCrossplane, "not a kind"},
		{"dynamic resource outside crossplane", platformMeta("platform.acme.io", "v1", "widgets", "", "x"), PlatformFamilyGrafana, "Widget"},
		{"unknown family", platformMeta("platform.acme.io", "v1", "widgets", "", "x"), "flux", "Widget"},
		{"missing kind on dynamic", platformMeta("platform.acme.io", "v1", "widgets", "", "x"), PlatformFamilyCrossplane, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if _, err := NewPlatformResourceEnvelope(platformFactContext(), PlatformResourceObject{Meta: tc.meta, Family: tc.family, Kind: tc.kind}); err == nil {
				t.Fatalf("expected an error: the reducer would quarantine %s", tc.name)
			}
		})
	}
}

func TestPlatformGVRRulesMirrorTheReducer(t *testing.T) {
	t.Parallel()

	staticOK := []struct{ group, resource, kind, family string }{
		{"argoproj.io", "appprojects", "AppProject", PlatformFamilyArgoCD},
		{"pkg.crossplane.io", "configurations", "Configuration", PlatformFamilyCrossplane},
		{"aws.upbound.io", "providerconfigs", "ProviderConfig", PlatformFamilyCrossplane},
		{"kubernetes.crossplane.io", "providerconfigs", "ProviderConfig", PlatformFamilyCrossplane},
		{"karpenter.sh", "nodepools", "NodePool", PlatformFamilyKarpenter},
		{"karpenter.k8s.aws", "ec2nodeclasses", "EC2NodeClass", PlatformFamilyKarpenter},
		{"grafana.integreatly.org", "grafanadashboards", "GrafanaDashboard", PlatformFamilyGrafana},
		{"grafana.integreatly.org", "grafanafolders", "GrafanaFolder", PlatformFamilyGrafana},
	}
	for _, tc := range staticOK {
		kind, err := ResolvePlatformKind(tc.family, tc.group, tc.resource, "")
		if err != nil || kind != tc.kind {
			t.Errorf("ResolvePlatformKind(%s, %s/%s) = %q, %v; want %q", tc.family, tc.group, tc.resource, kind, err, tc.kind)
		}
	}
	// ".upbound.io" itself is not a provider group: the suffix needs a prefix.
	if _, err := ResolvePlatformKind(PlatformFamilyCrossplane, ".upbound.io", "providerconfigs", ""); err == nil {
		t.Error("group equal to the bare suffix must be rejected")
	}
	if _, err := ResolvePlatformKind(PlatformFamilyCrossplane, "example.com", "providerconfigs", ""); err == nil {
		t.Error("providerconfigs under a non-crossplane group must be rejected")
	}
	for _, resource := range []string{"secrets", "configmaps", "roles", "clusterrolebindings", "serviceaccounts", "pods", "deployments", "applications", "helmreleases"} {
		if _, err := ResolvePlatformKind(PlatformFamilyCrossplane, "platform.acme.io", resource, "Thing"); err == nil {
			t.Errorf("dynamic resource %q must be rejected", resource)
		}
	}
	for _, group := range []string{"argoproj.io", "sub.argoproj.io", "k8s.io", "x.k8s.io", "kubernetes.io", "karpenter.sh", "external-secrets.io", "apps", "batch", ""} {
		if _, err := ResolvePlatformKind(PlatformFamilyCrossplane, group, "widgets", "Widget"); err == nil {
			t.Errorf("dynamic group %q must be rejected", group)
		}
	}
	for _, kind := range []string{"", "lower", "Has Space", "Has-Dash", "1Digit", strings.Repeat("A", 64)} {
		if _, err := ResolvePlatformKind(PlatformFamilyCrossplane, "platform.acme.io", "widgets", kind); err == nil {
			t.Errorf("dynamic kind %q must be rejected", kind)
		}
	}
	if kind, err := ResolvePlatformKind(PlatformFamilyCrossplane, "platform.acme.io", "widgets", strings.Repeat("A", 63)); err != nil || len(kind) != 63 {
		t.Errorf("63-byte kind rejected: %v", err)
	}
}

// platformResourcesFixture is one platform resource of every static kind and
// both dynamic Crossplane shapes, with canary-bearing inputs.
func platformResourcesFixture() []PlatformResourceObject {
	count := int32(1)
	return []PlatformResourceObject{
		{
			Meta: platformMeta("argoproj.io", "v1alpha1", "appprojects", "argocd", "payments"), Family: PlatformFamilyArgoCD, Kind: "AppProject",
			ArgoCD: &PlatformArgoCDSummary{SourceRepos: []string{"https://bot:" + platformCanary + "@github.com/org/repo.git"}, RoleCount: &count},
		},
		{
			Meta: platformMeta("pkg.crossplane.io", "v1", "configurations", "", "platform"), Family: PlatformFamilyCrossplane, Kind: "Configuration",
			Crossplane: &PlatformCrossplaneSummary{PackageRef: "xpkg.upbound.io/acme/platform@sha256:" + strings.Repeat("b", 64)},
		},
		{
			Meta: platformMeta("aws.upbound.io", "v1beta1", "providerconfigs", "", "default"), Family: PlatformFamilyCrossplane, Kind: "ProviderConfig",
			Crossplane: &PlatformCrossplaneSummary{CredentialSecretName: "aws-creds"},
		},
		{
			Meta: platformMeta("platform.acme.io", "v1alpha1", "databases", "shop", "orders-db"), Family: PlatformFamilyCrossplane, Kind: "Database",
			Crossplane: &PlatformCrossplaneSummary{CompositeRefName: "orders-db-x7k2p"},
		},
		{
			Meta: platformMeta("karpenter.sh", "v1", "nodepools", "", "general"), Family: PlatformFamilyKarpenter, Kind: "NodePool",
			Karpenter: &PlatformKarpenterSummary{NodeClassRef: "default", LimitKeys: []string{"cpu"}},
		},
		{
			Meta: platformMeta("grafana.integreatly.org", "v1beta1", "grafanadashboards", "monitoring", "latency"), Family: PlatformFamilyGrafana, Kind: "GrafanaDashboard",
			Conditions: []ConditionSummary{{Type: "DashboardSynchronized", Status: "True", Reason: "ApplySuccessful"}},
			Grafana:    &PlatformGrafanaSummary{DashboardUID: "abc123"},
		},
	}
}
