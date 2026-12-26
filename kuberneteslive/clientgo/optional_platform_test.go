// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// platformByName indexes platform resources by "resource/name".
func platformByName(out kuberneteslive.OptionalResources) map[string]kuberneteslive.PlatformResourceObject {
	byName := map[string]kuberneteslive.PlatformResourceObject{}
	for _, object := range out.PlatformResources {
		byName[object.Meta.Resource+"/"+object.Meta.Name] = object
	}
	return byName
}

func platformAdapter(t *testing.T) (*Adapter, *fake.Clientset, interface{ Actions() []k8stesting.Action }) {
	t.Helper()
	client := fake.NewClientset()
	adapter, dynamicClient := canaryAdapter(t, client)
	return adapter, client, dynamicClient
}

func TestPlatformCollectsEveryFamilyWithTypedSummaries(t *testing.T) {
	t.Parallel()

	adapter, _, dynamicClient := platformAdapter(t)
	out := listOptional(t, adapter)
	if len(out.Gaps) != 0 {
		t.Fatalf("gaps = %+v, want none", out.Gaps)
	}
	got := platformByName(out)
	var names []string
	for name := range got {
		names = append(names, name)
	}
	sort.Strings(names)
	want := []string{
		"appprojects/payments", "configurations/mirror", "configurations/platform",
		"databases/orders-db", "ec2nodeclasses/default", "grafanadashboards/latency", "grafanafolders/platform",
		"nodepools/general", "providerconfigs/default", "providerconfigs/k8s", "xdatabases/orders-db-x7k2p",
	}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("platform resources = %v, want %v", names, want)
	}

	project := got["appprojects/payments"]
	if project.Family != kuberneteslive.PlatformFamilyArgoCD || project.Kind != "AppProject" || project.Meta.Version != "v1alpha1" {
		t.Fatalf("appproject identity = %+v", project)
	}
	if project.ArgoCD == nil || *project.ArgoCD.DestinationCount != 2 || *project.ArgoCD.RoleCount != 1 || *project.ArgoCD.ClusterResourceWhitelistCount != 1 {
		t.Fatalf("appproject counts = %+v", project.ArgoCD)
	}
	if len(project.ArgoCD.SourceRepos) != 3 {
		t.Fatalf("appproject source repos = %v", project.ArgoCD.SourceRepos)
	}
	if len(project.Conditions) != 1 || project.Conditions[0] != (kuberneteslive.ConditionSummary{Type: "Ready", Status: "True", Reason: "Synced"}) {
		t.Fatalf("appproject conditions = %+v, want type/status/reason only", project.Conditions)
	}

	digest := got["configurations/platform"]
	if digest.Crossplane == nil || !strings.HasPrefix(digest.Crossplane.PackageRef, "xpkg.upbound.io/acme/platform@sha256:") {
		t.Fatalf("configuration = %+v", digest.Crossplane)
	}
	for name, secret := range map[string]string{"providerconfigs/default": "aws-creds", "providerconfigs/k8s": "k8s-creds"} {
		if object := got[name]; object.Kind != "ProviderConfig" || object.Crossplane == nil || object.Crossplane.CredentialSecretName != secret {
			t.Fatalf("%s = %+v / %+v, want secret name %q", name, object, object.Crossplane, secret)
		}
	}
	if got["providerconfigs/k8s"].Meta.APIGroup != "kubernetes.crossplane.io" {
		t.Fatalf("provider config group = %q", got["providerconfigs/k8s"].Meta.APIGroup)
	}
	claim, composite := got["databases/orders-db"], got["xdatabases/orders-db-x7k2p"]
	if claim.Kind != "Database" || claim.Meta.Namespace != "shop" || claim.Crossplane.CompositeRefName != "orders-db-x7k2p" || claim.Crossplane.ProviderRefName != "default" {
		t.Fatalf("claim = %+v / %+v", claim, claim.Crossplane)
	}
	if composite.Kind != "XDatabase" || composite.Meta.Version != "v1alpha1" || composite.Crossplane.ClaimRefName != "orders-db" {
		t.Fatalf("composite = %+v / %+v", composite, composite.Crossplane)
	}

	pool := got["nodepools/general"]
	if pool.Meta.Version != "v1" || pool.Karpenter == nil || pool.Karpenter.NodeClassRef != "default" || pool.Karpenter.DisruptionPolicy != "WhenEmptyOrUnderutilized" {
		t.Fatalf("nodepool = %+v / %+v", pool, pool.Karpenter)
	}
	if strings.Join(pool.Karpenter.RequirementKeys, ",") != "karpenter.sh/capacity-type,topology.kubernetes.io/zone" ||
		strings.Join(pool.Karpenter.LimitKeys, ",") != "cpu,memory" {
		t.Fatalf("nodepool keys = %+v", pool.Karpenter)
	}
	class := got["ec2nodeclasses/default"]
	if class.Karpenter == nil || class.Karpenter.RoleName != "KarpenterNodeRole" || class.Karpenter.AMISelectorAlias != "al2023@latest" {
		t.Fatalf("ec2nodeclass = %+v", class.Karpenter)
	}
	dash := got["grafanadashboards/latency"]
	if dash.Grafana == nil || dash.Grafana.DashboardUID != "latency-uid" || dash.Grafana.FolderRef != "platform" || dash.Grafana.InstanceSelectorLabels["dashboards"] != "grafana" {
		t.Fatalf("dashboard = %+v", dash.Grafana)
	}
	if folder := got["grafanafolders/platform"]; folder.Grafana == nil || folder.Grafana.InstanceSelectorLabels["dashboards"] != "grafana" {
		t.Fatalf("folder = %+v", folder.Grafana)
	}

	listed := listedResources(dynamicClient.Actions())
	for _, forbidden := range []string{
		"karpenter.sh/v1beta1/nodepools",
		hostileRBACGroup + "/v1/clusterroles", hostileEvilGroup + "/v1/secrets", hostileEvilGroup + "/v1/widgets",
		"ec2.aws.upbound.io/v1beta1/providerconfigs", "aws.upbound.io/v1beta1/providerconfigusages",
		"pkg.crossplane.io/v1/providers", "apiextensions.crossplane.io/v1/compositions",
		"grafana.integreatly.org/v1beta1/grafanas", "argoproj.io/v1alpha1/applicationsets-as-platform",
	} {
		if listed[forbidden] != 0 {
			t.Errorf("listed %s %d times, want never", forbidden, listed[forbidden])
		}
	}
	for resource, count := range listed {
		if strings.HasSuffix(resource, "/secrets") {
			t.Errorf("listed %s (%d), the collector must never list Secrets", resource, count)
		}
	}
}

// TestPlatformRejectsXRDsTheReducerWouldQuarantine proves a hostile XRD is
// refused before any list or discovery call for its resources, and reported as
// a rejected probe so an operator can see why a claim kind is missing.
func TestPlatformRejectsXRDsTheReducerWouldQuarantine(t *testing.T) {
	t.Parallel()

	adapter, _, dynamicClient := platformAdapter(t)
	out := listOptional(t, adapter)
	rejected := map[string]int{}
	for _, probe := range out.Probes {
		if probe.Outcome == kuberneteslive.OptionalProbeRejected {
			rejected[probe.GroupVersion]++
			if probe.ResourceScope != kuberneteslive.ResourceScopeCrossplaneComposites && probe.ResourceScope != kuberneteslive.ResourceScopeCrossplaneClaims {
				t.Errorf("rejected probe scope = %q, want a closed crossplane scope", probe.ResourceScope)
			}
		}
	}
	for _, gv := range []string{hostileRBACGroup + "/v1alpha1", hostileEvilGroup + "/v1alpha1"} {
		if rejected[gv] == 0 {
			t.Errorf("no rejected probe for %s (rejected = %v)", gv, rejected)
		}
	}
	for resource := range listedResources(dynamicClient.Actions()) {
		if strings.HasPrefix(resource, hostileRBACGroup) || strings.HasPrefix(resource, hostileEvilGroup) {
			t.Errorf("listed %s", resource)
		}
	}
}

func TestPlatformMissingCRDsAreSilent(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, map[string][]string{"apps/v1": {"deployments"}})
	adapter := NewAdapter(client, WithDynamicClient(newOptionalDynamic()))
	out := listOptional(t, adapter)
	if len(out.PlatformResources) != 0 || len(out.Gaps) != 0 {
		t.Fatalf("platform = %d, gaps = %+v; want nothing for a cluster without the CRDs", len(out.PlatformResources), out.Gaps)
	}
	for _, probe := range out.Probes {
		if probe.Outcome != kuberneteslive.OptionalProbeAbsent {
			t.Errorf("probe %+v, want absent", probe)
		}
	}
}

// TestPlatformForbiddenFamilyIsAGapNotAFailure proves partial RBAC degrades
// one family into a scoped gap while every other platform family collects.
func TestPlatformForbiddenFamilyIsAGapNotAFailure(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, dynamicClient := canaryAdapter(t, client)
	forbid := func(resource string) {
		dynamicClient.PrependReactor("list", resource, func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "", errors.New("denied"))
		})
	}
	forbid("nodepools")
	forbid("grafanadashboards")
	forbid("compositeresourcedefinitions")
	out := listOptional(t, adapter)
	gaps := gapsByScope(out.Gaps)
	for _, scope := range []string{kuberneteslive.ResourceScopeNodePools, kuberneteslive.ResourceScopeGrafanaDashboards, kuberneteslive.ResourceScopeCrossplaneXRDs} {
		if gaps[scope] != kuberneteslive.WarningForbiddenResource {
			t.Errorf("gap for %s = %q, want forbidden_resource (gaps = %v)", scope, gaps[scope], gaps)
		}
	}
	got := platformByName(out)
	for _, name := range []string{"appprojects/payments", "ec2nodeclasses/default", "providerconfigs/default", "grafanafolders/platform"} {
		if _, ok := got[name]; !ok {
			t.Errorf("%s missing: a forbidden family must not stop the others", name)
		}
	}
	if _, ok := got["nodepools/general"]; ok {
		t.Error("nodepools/general collected despite a forbidden list")
	}
}

func TestPlatformForbiddenDiscoveryIsAGap(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, _ := canaryAdapter(t, client)
	client.PrependReactor("get", "group", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "group"}, "", errors.New("denied"))
	})
	out := listOptional(t, adapter)
	if gapsByScope(out.Gaps)[kuberneteslive.ResourceScopeCrossplaneProviderConfigs] != kuberneteslive.WarningForbiddenResource {
		t.Fatalf("gaps = %v, want a forbidden providerconfigs gap when group discovery is denied", out.Gaps)
	}
	if _, ok := platformByName(out)["nodepools/general"]; !ok {
		t.Error("static families must still collect when group discovery is denied")
	}
}

// TestPlatformClaimCRDNotEstablishedIsAGap proves an XRD whose Claim CRD
// vanished between discovery and list (404) is a scoped gap, not a hard error.
func TestPlatformClaimCRDNotEstablishedIsAGap(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, dynamicClient := canaryAdapter(t, client)
	dynamicClient.PrependReactor("list", "databases", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "databases"}, "")
	})
	out, err := adapter.ListOptionalResources(context.Background())
	if err != nil {
		t.Fatalf("ListOptionalResources() error = %v, want a gap", err)
	}
	if gapsByScope(out.Gaps)[kuberneteslive.ResourceScopeCrossplaneClaims] != kuberneteslive.WarningResourceUnavailable {
		t.Fatalf("gaps = %v, want resource_unavailable for claims", out.Gaps)
	}
	if _, ok := platformByName(out)["xdatabases/orders-db-x7k2p"]; !ok {
		t.Error("the composite resource must still collect")
	}
}

// TestPlatformDiscoveryWithoutGroupListingSkipsProviderConfigs covers a
// discoverer that cannot enumerate groups: ProviderConfigs are skipped, the
// other families are unaffected, and nothing fails.
func TestPlatformDiscoveryWithoutGroupListingSkipsProviderConfigs(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, _ := canaryAdapter(t, client)
	adapter.discovery = stubDiscovery{inner: client.Discovery().(groupVersionDiscoverer)}
	out := listOptional(t, adapter)
	got := platformByName(out)
	if _, ok := got["providerconfigs/default"]; ok {
		t.Error("providerconfigs collected without group enumeration")
	}
	if _, ok := got["nodepools/general"]; !ok {
		t.Error("static families must still collect")
	}
}

func TestPlatformProviderConfigGroupBounds(t *testing.T) {
	t.Parallel()

	for group, want := range map[string]bool{
		"aws.upbound.io": true, "aws.m.upbound.io": true, "kubernetes.crossplane.io": true, "helm.crossplane.io": true,
		"pkg.crossplane.io": true, "ec2.aws.upbound.io": false, "upbound.io": false, ".upbound.io": false,
		"example.com": false, "aws.example.com": false, "a.b.crossplane.io": false,
	} {
		if got := providerConfigGroupCandidate(group); got != want {
			t.Errorf("providerConfigGroupCandidate(%q) = %v, want %v", group, got, want)
		}
	}
}

// TestPlatformDisabledFamiliesAreNeverRead proves an operator-disabled
// family costs nothing: no discovery probe, no list, and no fact, while every
// other family still collects.
func TestPlatformDisabledFamiliesAreNeverRead(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, allOptionalGroupVersions())
	dynamicClient := newOptionalDynamic(platformCRDs()...)
	adapter := NewAdapter(client, WithDynamicClient(dynamicClient),
		WithDisabledPlatformFamilies(kuberneteslive.PlatformFamilyCrossplane, kuberneteslive.PlatformFamilyGrafana))
	out := listOptional(t, adapter)
	got := platformByName(out)
	for _, name := range []string{"appprojects/payments", "nodepools/general", "ec2nodeclasses/default"} {
		if _, ok := got[name]; !ok {
			t.Errorf("%s missing: only the disabled families may be skipped", name)
		}
	}
	for name, object := range got {
		if object.Family == kuberneteslive.PlatformFamilyCrossplane || object.Family == kuberneteslive.PlatformFamilyGrafana {
			t.Errorf("%s collected although its family is disabled", name)
		}
	}
	for resource := range listedResources(dynamicClient.Actions()) {
		for _, banned := range []string{"crossplane.io", "upbound.io", platformGroup, "grafana.integreatly.org"} {
			if strings.Contains(resource, banned) {
				t.Errorf("listed %s although its family is disabled", resource)
			}
		}
	}
	for _, probe := range out.Probes {
		switch probe.ResourceScope {
		case kuberneteslive.ResourceScopeCrossplaneConfigurations, kuberneteslive.ResourceScopeCrossplaneProviderConfigs,
			kuberneteslive.ResourceScopeCrossplaneXRDs, kuberneteslive.ResourceScopeCrossplaneClaims,
			kuberneteslive.ResourceScopeCrossplaneComposites, kuberneteslive.ResourceScopeGrafanaDashboards, kuberneteslive.ResourceScopeGrafanaFolders:
			t.Errorf("probe %+v recorded for a disabled family", probe)
		}
	}
}
