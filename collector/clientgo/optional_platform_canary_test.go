// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"bytes"
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	sdk "github.com/eshu-hq/eshu-sdk/collector"

	corecollector "github.com/eshu-hq/eshu-collector-kubernetes-live/collector"
)

// platformLeakProbes are values the platform fixtures seed into fields the
// collector must never read: Secret key and namespace, role and policy
// text, node user data, dashboard JSON, and Secret-bearing references.
var platformLeakProbes = []string{
	"crossplane-system", "export TOKEN", `"panels"`, "jwtTokens", "contentCache", "packagePullSecrets",
	"datasourceName", "writeConnectionSecretToRef", "assumeRoleChain", "userData", "private_token",
	"Payments project", "deploy token",
}

// assertCanaryPlatformFacts proves every kubernetes_live.platform_resource
// fact in facts decodes into the typed schema with no unknown field, carries
// no condition message, spec blob, dashboard JSON, Secret value, or URL
// credential, and names a credentials Secret only through
// crossplane.credential_secret_name.
func assertCanaryPlatformFacts(t *testing.T, facts []sdk.Fact) {
	t.Helper()
	seen := map[string]kuberneteslivev1.PlatformResource{}
	for _, fact := range facts {
		if fact.Kind != corecollector.KubernetesPlatformResourceFactKind {
			continue
		}
		raw, err := json.Marshal(fact.Payload)
		if err != nil {
			t.Fatalf("marshal platform_resource payload: %v", err)
		}
		var generic map[string]any
		if err := json.Unmarshal(raw, &generic); err != nil {
			t.Fatal(err)
		}
		delete(generic, "collector_instance_id")
		strict, err := json.Marshal(generic)
		if err != nil {
			t.Fatal(err)
		}
		decoder := json.NewDecoder(bytes.NewReader(strict))
		decoder.DisallowUnknownFields()
		var payload kuberneteslivev1.PlatformResource
		if err := decoder.Decode(&payload); err != nil {
			t.Fatalf("platform_resource payload has a field outside the typed schema: %v\n%s", err, raw)
		}
		for _, leak := range append([]string{canary, canaryToken, canaryQuery, `"message"`, `"spec"`}, platformLeakProbes...) {
			if strings.Contains(string(raw), leak) {
				t.Errorf("platform_resource %s leaks %q: %s", *payload.Name, leak, raw)
			}
		}
		for _, condition := range payload.Conditions {
			if condition.Type == nil && condition.Status == nil && condition.Reason == nil {
				t.Errorf("empty condition on %s", *payload.Name)
			}
		}
		if payload.Crossplane != nil && payload.Crossplane.CredentialSecretName != nil && payload.Kind != "ProviderConfig" {
			t.Errorf("%s carries a credential secret name but is a %s", *payload.Name, payload.Kind)
		}
		seen[payload.Kind+"/"+*payload.Name] = payload
	}
	want := []string{
		"AppProject/payments", "Configuration/platform", "Configuration/mirror", "ProviderConfig/default", "ProviderConfig/k8s",
		"Database/orders-db", "XDatabase/orders-db-x7k2p", "NodePool/general", "EC2NodeClass/default",
		"GrafanaDashboard/latency", "GrafanaFolder/platform",
	}
	for _, key := range want {
		if _, ok := seen[key]; !ok {
			t.Errorf("no platform_resource fact for %s (got %d)", key, len(seen))
		}
	}
	if len(seen) != len(want) {
		t.Errorf("platform_resource facts = %d, want %d: the hostile XRDs must produce none", len(seen), len(want))
	}
	if secret := seen["ProviderConfig/default"].Crossplane; secret == nil || secret.CredentialSecretName == nil || *secret.CredentialSecretName != "aws-creds" {
		t.Errorf("aws ProviderConfig crossplane summary = %+v, want credential_secret_name aws-creds", secret)
	}
	if mirror := seen["Configuration/mirror"].Crossplane; mirror == nil || mirror.PackageRef == nil || *mirror.PackageRef != "https://registry.example.test/acme/mirror:v1" {
		t.Errorf("mirror package_ref = %+v, want URL credentials and query stripped", mirror)
	}
	if project := seen["AppProject/payments"].ArgoCD; project == nil || len(project.SourceRepos) != 3 || project.RoleCount == nil || *project.RoleCount != 1 {
		t.Errorf("appproject summary = %+v, want 3 sanitized source repos and a role count", project)
	}
	for _, repo := range seen["AppProject/payments"].ArgoCD.SourceRepos {
		if strings.Contains(repo, "@") || strings.Contains(repo, "?") {
			t.Errorf("source repo %q still carries userinfo or a query", repo)
		}
	}
}

// TestPlatformConfigurationPackageBypassShapes seeds every credential-bearing
// reference shape the repo knows (bypassCharts, bypassRepoURLs) as a
// Configuration package, plus scheme-less shapes with a query, matrix
// parameter, or encoded userinfo, and proves none reaches a fact.
func TestPlatformConfigurationPackageBypassShapes(t *testing.T) {
	t.Parallel()

	refs := append(append([]string{}, bypassCharts...), bypassRepoURLs...)
	refs = append(refs,
		"xpkg.upbound.io/acme/pkg:v1?token="+canaryToken,
		"xpkg.upbound.io/acme/pkg@sha256:"+canaryToken,
		canaryToken+"%40xpkg.upbound.io/acme/pkg:v1",
	)
	var objects []runtime.Object
	for i, ref := range refs {
		objects = append(objects, crd("pkg.crossplane.io/v1", "Configuration", "", "bypass-"+strconv.Itoa(i), map[string]any{
			"spec": map[string]any{"package": ref},
		}))
	}
	client := fake.NewClientset()
	serveGroupVersions(t, client, map[string][]string{"pkg.crossplane.io/v1": {"configurations"}})
	adapter := NewAdapter(client, WithDynamicClient(newOptionalDynamic(objects...)))
	out := listOptional(t, adapter)
	if len(out.PlatformResources) != len(refs) {
		t.Fatalf("platform resources = %d, want %d", len(out.PlatformResources), len(refs))
	}
	for _, object := range out.PlatformResources {
		envelope, err := corecollector.NewPlatformResourceEnvelope(platformTestContext(), object)
		if err != nil {
			t.Fatalf("NewPlatformResourceEnvelope(%s) error = %v", object.Meta.Name, err)
		}
		raw, err := json.Marshal(envelope.Payload)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), canaryToken) {
			t.Errorf("%s leaks the credential: %s", object.Meta.Name, raw)
		}
	}
}

func platformTestContext() corecollector.ObjectFactContext {
	return corecollector.ObjectFactContext{
		ClusterID: "canary-cluster", GenerationID: "gen-1", CollectorInstanceID: "k8s-canary",
		FencingToken: 1, ObservedAt: time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC), SourceURI: "https://kubernetes.default.svc",
	}
}
