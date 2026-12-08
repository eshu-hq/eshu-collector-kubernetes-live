// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/collector"
)

// stubDiscovery fails chosen group-versions and delegates the rest.
type stubDiscovery struct {
	inner groupVersionDiscoverer
	errs  map[string]error
}

func (s stubDiscovery) ServerResourcesForGroupVersion(gv string) (*metav1.APIResourceList, error) {
	if err, ok := s.errs[gv]; ok {
		return nil, err
	}
	return s.inner.ServerResourcesForGroupVersion(gv)
}

// listOptional runs ListOptionalResources and fails the test on error.
func listOptional(t *testing.T, adapter *Adapter) collector.OptionalResources {
	t.Helper()
	out, err := adapter.ListOptionalResources(context.Background())
	if err != nil {
		t.Fatalf("ListOptionalResources() error = %v", err)
	}
	return out
}

// gapsByScope indexes gaps by resource scope.
func gapsByScope(gaps []collector.OptionalResourceGap) map[string]string {
	out := make(map[string]string, len(gaps))
	for _, gap := range gaps {
		out[gap.ResourceScope] = gap.Reason
	}
	return out
}

// listedResources returns "group/version/resource" for every dynamic list.
func listedResources(actions []k8stesting.Action) map[string]int {
	out := map[string]int{}
	for _, action := range actions {
		if action.GetVerb() == "list" {
			gvr := action.GetResource()
			out[gvr.Group+"/"+gvr.Version+"/"+gvr.Resource]++
		}
	}
	return out
}

func TestOptionalAllPresentCollectsEveryFamilyOnce(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, dynamicClient := canaryAdapter(t, client)
	out := listOptional(t, adapter)
	if len(out.Gaps) != 0 {
		t.Fatalf("gaps = %+v, want none", out.Gaps)
	}
	if len(out.ExternalSecrets) != 2 || len(out.GatewayRoutes) != 2 || len(out.GitOpsApplications) != 4 {
		t.Fatalf("counts = %d external secrets, %d routes, %d apps; want 2, 2, 4",
			len(out.ExternalSecrets), len(out.GatewayRoutes), len(out.GitOpsApplications))
	}
	for _, binding := range out.ExternalSecrets {
		if binding.SourceKind == "ExternalSecret" && binding.Meta.Version != "v1" {
			t.Fatalf("ExternalSecret collected at %q, want v1 preferred over v1beta1", binding.Meta.Version)
		}
	}
	listed := listedResources(dynamicClient.Actions())
	if listed["external-secrets.io/v1beta1/externalsecrets"] != 0 || listed["external-secrets.io/v1/externalsecrets"] != 1 {
		t.Fatalf("externalsecrets lists = %v, want v1 once and v1beta1 never", listed)
	}
	if len(listed) != 9 {
		t.Fatalf("listed %d resources (%v), want the 9 served families", len(listed), listed)
	}
	discoveryGets := 0
	for _, action := range client.Actions() {
		if action.GetVerb() == "get" && action.GetResource().Resource == "resource" {
			discoveryGets++
		}
	}
	if discoveryGets != 6 {
		t.Fatalf("discovery lookups = %d, want 6 (one per probed group-version, v1beta1 never asked)", discoveryGets)
	}
	for _, probe := range out.Probes {
		if probe.Outcome != collector.OptionalProbeServed {
			t.Errorf("probe %+v, want served", probe)
		}
	}
}

// TestOptionalV1beta1OnlyFallback serves external-secrets.io/v1 without the
// externalsecrets resource (only secretstores), so v1beta1 is the one
// version that serves it.
func TestOptionalV1beta1OnlyFallback(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, map[string][]string{
		"external-secrets.io/v1":      {"secretstores"},
		"external-secrets.io/v1beta1": {"externalsecrets"},
	})
	adapter := NewAdapter(client, WithDynamicClient(newOptionalDynamic(canaryCRDs()...)))
	out := listOptional(t, adapter)
	if len(out.ExternalSecrets) != 1 || out.ExternalSecrets[0].Meta.Version != "v1beta1" {
		t.Fatalf("external secrets = %+v, want the one v1beta1 object", out.ExternalSecrets)
	}
	if got := out.ExternalSecrets[0].StoreKind; got != "SecretStore" {
		t.Fatalf("StoreKind = %q, want the SecretStore default", got)
	}
}

// TestOptionalPartialInstallSkipsAbsentFamiliesSilently serves only ESO and
// Argo CD: Flux and Gateway API are absent, never listed, and never gaps.
func TestOptionalPartialInstallSkipsAbsentFamiliesSilently(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, map[string][]string{
		"external-secrets.io/v1": {"externalsecrets"},
		"argoproj.io/v1alpha1":   {"applications", "applicationsets"},
	})
	dynamicClient := newOptionalDynamic(canaryCRDs()...)
	out := listOptional(t, NewAdapter(client, WithDynamicClient(dynamicClient)))
	if len(out.Gaps) != 0 || len(out.GatewayRoutes) != 0 {
		t.Fatalf("gaps %+v routes %d, want none", out.Gaps, len(out.GatewayRoutes))
	}
	if len(out.ExternalSecrets) != 1 || len(out.GitOpsApplications) != 2 {
		t.Fatalf("external secrets %d apps %d, want 1 and 2", len(out.ExternalSecrets), len(out.GitOpsApplications))
	}
	for gvr := range listedResources(dynamicClient.Actions()) {
		if strings.Contains(gvr, "fluxcd") || strings.Contains(gvr, gatewayAPIGroup) || strings.Contains(gvr, "secrets-store") {
			t.Errorf("listed absent family %s", gvr)
		}
	}
}

func TestOptionalAbsentClusterIsSilent(t *testing.T) {
	t.Parallel()

	dynamicClient := newOptionalDynamic()
	out := listOptional(t, NewAdapter(fake.NewClientset(), WithDynamicClient(dynamicClient)))
	if len(out.Gaps) != 0 || len(out.ExternalSecrets)+len(out.GatewayRoutes)+len(out.GitOpsApplications) != 0 {
		t.Fatalf("out = %+v, want nothing", out)
	}
	if n := len(dynamicClient.Actions()); n != 0 {
		t.Fatalf("dynamic actions = %d, want 0 on a cluster with no optional CRDs", n)
	}
	if len(out.Probes) != 9 {
		t.Fatalf("probes = %d, want one per family", len(out.Probes))
	}
	for _, probe := range out.Probes {
		if probe.Outcome != collector.OptionalProbeAbsent {
			t.Errorf("probe %+v, want absent", probe)
		}
	}
}

// TestOptionalForbiddenIsAScopedGap covers a 403 list (Argo Applications) and
// a 403 discovery lookup (Gateway API): each is a forbidden_resource gap for
// its own families while the rest still collect.
func TestOptionalForbiddenIsAScopedGap(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, dynamicClient := canaryAdapter(t, client)
	dynamicClient.PrependReactor("list", "applications", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "argoproj.io", Resource: "applications"}, "", errors.New("denied"))
	})
	adapter.discovery = stubDiscovery{inner: client.Discovery(), errs: map[string]error{
		gatewayAPIGroup + "/v1": apierrors.NewForbidden(schema.GroupResource{}, "", errors.New("denied")),
	}}
	out := listOptional(t, adapter)
	want := map[string]string{
		collector.ResourceScopeArgoApplications: collector.WarningForbiddenResource,
		collector.ResourceScopeGateways:         collector.WarningForbiddenResource,
		collector.ResourceScopeHTTPRoutes:       collector.WarningForbiddenResource,
		collector.ResourceScopeGRPCRoutes:       collector.WarningForbiddenResource,
	}
	if got := gapsByScope(out.Gaps); len(got) != len(want) {
		t.Fatalf("gaps = %v, want %v", got, want)
	} else {
		for scope, reason := range want {
			if got[scope] != reason {
				t.Errorf("gap %s = %q, want %q", scope, got[scope], reason)
			}
		}
	}
	if len(out.ExternalSecrets) != 2 || len(out.GitOpsApplications) != 3 {
		t.Fatalf("external secrets %d apps %d, want 2 and 3 (applicationsets and Flux still collect)", len(out.ExternalSecrets), len(out.GitOpsApplications))
	}
}

// TestOptionalGroupDiscoveryFailureIsScoped proves one broken group's
// discovery (discovery.ErrGroupDiscoveryFailed, or a 503 from an aggregated
// APIService) degrades only that group's families.
func TestOptionalGroupDiscoveryFailureIsScoped(t *testing.T) {
	t.Parallel()

	gatewayGV := schema.GroupVersion{Group: gatewayAPIGroup, Version: "v1"}
	for name, err := range map[string]error{
		"group discovery failed": &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{gatewayGV: errors.New("stale")}},
		"service unavailable":    apierrors.NewServiceUnavailable("aggregated api down"),
	} {
		client := fake.NewClientset()
		adapter, _ := canaryAdapter(t, client)
		adapter.discovery = stubDiscovery{inner: client.Discovery(), errs: map[string]error{gatewayGV.String(): err}}
		out := listOptional(t, adapter)
		got := gapsByScope(out.Gaps)
		for _, scope := range []string{collector.ResourceScopeGateways, collector.ResourceScopeHTTPRoutes, collector.ResourceScopeGRPCRoutes} {
			if got[scope] != collector.WarningDiscoveryFailed {
				t.Errorf("%s: gap %s = %q, want discovery_failed", name, scope, got[scope])
			}
		}
		if len(got) != 3 || len(out.ExternalSecrets) != 2 || len(out.GitOpsApplications) != 4 {
			t.Errorf("%s: gaps %v, %d external secrets, %d apps; want only Gateway API degraded", name, got, len(out.ExternalSecrets), len(out.GitOpsApplications))
		}
	}
}

func TestOptionalDiscoveryTransportErrorIsHard(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, _ := canaryAdapter(t, client)
	adapter.discovery = stubDiscovery{inner: client.Discovery(), errs: map[string]error{
		"external-secrets.io/v1": errors.New("connection refused"),
	}}
	if _, err := adapter.ListOptionalResources(context.Background()); err == nil || !strings.Contains(err.Error(), "discover external-secrets.io/v1") {
		t.Fatalf("error = %v, want the discovery transport error", err)
	}
}

func TestOptionalListErrorsAreClassified(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, dynamicClient := canaryAdapter(t, client)
	dynamicClient.PrependReactor("list", "kustomizations", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "kustomizations"}, "")
	})
	out := listOptional(t, adapter)
	if got := gapsByScope(out.Gaps); got[collector.ResourceScopeFluxKustomizations] != collector.WarningResourceUnavailable || len(got) != 1 {
		t.Fatalf("gaps = %v, want kustomizations resource_unavailable (CRD removed after discovery)", got)
	}

	adapter, dynamicClient = canaryAdapter(t, fake.NewClientset())
	dynamicClient.PrependReactor("list", "helmreleases", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("boom")
	})
	if _, err := adapter.ListOptionalResources(context.Background()); err == nil || !strings.Contains(err.Error(), "helmreleases") {
		t.Fatalf("error = %v, want the first-page list failure", err)
	}
}

func TestOptionalWithoutDynamicClientFails(t *testing.T) {
	t.Parallel()

	if _, err := NewAdapter(fake.NewClientset()).ListOptionalResources(context.Background()); err == nil {
		t.Fatal("ListOptionalResources() error = nil, want a missing dynamic client to fail, not skip")
	}
}

// pagingDynamic serves one GVR through page so a test can observe Limit and
// Continue: the dynamic fake strips both from the ListOptions it records.
type pagingDynamic struct {
	dynamic.Interface
	gvr  schema.GroupVersionResource
	page func(metav1.ListOptions) (*unstructured.UnstructuredList, error)
}

func (p pagingDynamic) Resource(gvr schema.GroupVersionResource) dynamic.NamespaceableResourceInterface {
	if gvr != p.gvr {
		return p.Interface.Resource(gvr)
	}
	return pagingResource{NamespaceableResourceInterface: p.Interface.Resource(gvr), page: p.page}
}

// pagingResource overrides List on one resource.
type pagingResource struct {
	dynamic.NamespaceableResourceInterface
	page func(metav1.ListOptions) (*unstructured.UnstructuredList, error)
}

func (r pagingResource) Namespace(string) dynamic.ResourceInterface { return r }

func (r pagingResource) List(_ context.Context, opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
	return r.page(opts)
}

// TestOptionalListsPaginate proves optional lists send Limit and follow the
// continue token to the end.
func TestOptionalListsPaginate(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	adapter, dynamicClient := canaryAdapter(t, client)
	adapter.pageSize = 1
	var limits []int64
	adapter.dynamic = pagingDynamic{
		Interface: dynamicClient,
		gvr:       schema.GroupVersionResource{Group: gatewayAPIGroup, Version: "v1", Resource: "httproutes"},
		page: func(opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
			limits = append(limits, opts.Limit)
			start := 0
			if opts.Continue != "" {
				start, _ = strconv.Atoi(opts.Continue)
			}
			list := &unstructured.UnstructuredList{}
			list.Items = []unstructured.Unstructured{*crd(gatewayAPIGroup+"/v1", "HTTPRoute", "shop", "route-"+strconv.Itoa(start), nil)}
			if start < 2 {
				list.SetContinue(strconv.Itoa(start + 1))
			}
			return list, nil
		},
	}
	out := listOptional(t, adapter)
	routes := 0
	for _, route := range out.GatewayRoutes {
		if route.RouteKind == "HTTPRoute" {
			routes++
		}
	}
	if routes != 3 || len(limits) != 3 {
		t.Fatalf("HTTPRoutes = %d over %d pages, want 3 over 3", routes, len(limits))
	}
	for _, limit := range limits {
		if limit != 1 {
			t.Fatalf("Limit = %d, want the adapter page size", limit)
		}
	}
}
