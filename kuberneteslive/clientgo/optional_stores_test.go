// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"errors"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// storeAdapter builds an adapter serving storeGroupVersions over objects.
func storeAdapter(t *testing.T, served map[string][]string, objects ...runtime.Object) (*Adapter, *fake.Clientset) {
	t.Helper()
	client := fake.NewClientset()
	serveGroupVersions(t, client, served)
	return NewAdapter(client, WithDynamicClient(newOptionalDynamic(objects...))), client
}

// providersByName indexes ExternalSecret providers by object name.
func providersByName(t *testing.T, out kuberneteslive.OptionalResources) map[string]string {
	t.Helper()
	got := map[string]string{}
	for _, binding := range out.ExternalSecrets {
		if binding.SourceKind != "ExternalSecret" {
			continue
		}
		if _, dup := got[binding.Meta.Name]; dup {
			t.Fatalf("ExternalSecret %q collected twice", binding.Meta.Name)
		}
		got[binding.Meta.Name] = binding.Provider
	}
	return got
}

// TestStoreProviderResolution proves every ExternalSecret resolves its
// provider from the store its secretStoreRef names: namespaced stores only in
// the ExternalSecret's own namespace, cluster stores by name, an omitted kind
// as SecretStore, and every ambiguous or unknown case fails closed to "".
func TestStoreProviderResolution(t *testing.T) {
	t.Parallel()

	adapter, _ := storeAdapter(t, storeGroupVersions(), storeResolutionCRDs()...)
	out := listOptional(t, adapter)
	if len(out.Gaps) != 0 {
		t.Fatalf("gaps = %+v, want none", out.Gaps)
	}
	got := providersByName(t, out)
	if len(got) != len(wantStoreProviders) {
		t.Fatalf("collected %d ExternalSecrets (%v), want %d", len(got), got, len(wantStoreProviders))
	}
	for name, want := range wantStoreProviders {
		if got[name] != want {
			t.Errorf("ExternalSecret %s provider = %q, want %q", name, got[name], want)
		}
	}
}

// TestStoreProviderListsOnlyNeededStoreKinds proves a cluster whose
// ExternalSecrets name only namespaced stores never lists ClusterSecretStores,
// and a cluster with no ExternalSecrets lists neither store kind.
func TestStoreProviderListsOnlyNeededStoreKinds(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, storeGroupVersions())
	dynamicClient := newOptionalDynamic(
		secretStore("shop", "aws-store", canaryAWSProvider()),
		storeExternalSecret("shop", "orders-db", storeRef("aws-store", ""), nil),
	)
	out := listOptional(t, NewAdapter(client, WithDynamicClient(dynamicClient)))
	if got := providersByName(t, out); got["orders-db"] != "aws" {
		t.Fatalf("orders-db provider = %q, want aws", got["orders-db"])
	}
	listed := listedResources(dynamicClient.Actions())
	if listed["external-secrets.io/v1/secretstores"] != 1 || listed["external-secrets.io/v1/clustersecretstores"] != 0 {
		t.Fatalf("store lists = %v, want secretstores once and clustersecretstores never", listed)
	}

	client = fake.NewClientset()
	serveGroupVersions(t, client, storeGroupVersions())
	dynamicClient = newOptionalDynamic(secretStore("shop", "aws-store", canaryAWSProvider()))
	out = listOptional(t, NewAdapter(client, WithDynamicClient(dynamicClient)))
	listed = listedResources(dynamicClient.Actions())
	if listed["external-secrets.io/v1/secretstores"] != 0 || listed["external-secrets.io/v1/clustersecretstores"] != 0 {
		t.Fatalf("store lists = %v, want none with no ExternalSecrets", listed)
	}
	for _, probe := range out.Probes {
		if probe.ResourceScope == kuberneteslive.ResourceScopeSecretStores || probe.ResourceScope == kuberneteslive.ResourceScopeClusterSecretStores {
			t.Fatalf("probe %+v, want no store probe when nothing needs resolution", probe)
		}
	}
}

// TestStoreProviderUnservedStoresAreSilent proves an ESO install that does
// not serve the store kinds leaves Provider empty with no gap and an absent
// probe for each store kind.
func TestStoreProviderUnservedStoresAreSilent(t *testing.T) {
	t.Parallel()

	adapter, _ := storeAdapter(t, map[string][]string{"external-secrets.io/v1": {"externalsecrets"}}, storeResolutionCRDs()...)
	out := listOptional(t, adapter)
	if len(out.Gaps) != 0 {
		t.Fatalf("gaps = %+v, want none for unserved store kinds", out.Gaps)
	}
	for name, provider := range providersByName(t, out) {
		if provider != "" {
			t.Errorf("ExternalSecret %s provider = %q, want empty with no store served", name, provider)
		}
	}
	absent := map[string]bool{}
	for _, probe := range out.Probes {
		if probe.Outcome == kuberneteslive.OptionalProbeAbsent {
			absent[probe.ResourceScope] = true
		}
	}
	if !absent[kuberneteslive.ResourceScopeSecretStores] || !absent[kuberneteslive.ResourceScopeClusterSecretStores] {
		t.Fatalf("probes = %+v, want both store kinds absent", out.Probes)
	}
}

// TestStoreProviderForbiddenStoreListIsScoped proves a 403 on the
// ClusterSecretStore list is one forbidden_resource gap for that scope: every
// ExternalSecret still collects, the namespaced store still resolves, and the
// ClusterSecretStore references stay empty.
func TestStoreProviderForbiddenStoreListIsScoped(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, storeGroupVersions())
	dynamicClient := newOptionalDynamic(storeResolutionCRDs()...)
	dynamicClient.PrependReactor("list", "clustersecretstores", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "external-secrets.io", Resource: "clustersecretstores"}, "", errors.New("denied"))
	})
	out := listOptional(t, NewAdapter(client, WithDynamicClient(dynamicClient)))
	gaps := gapsByScope(out.Gaps)
	if len(gaps) != 1 || gaps[kuberneteslive.ResourceScopeClusterSecretStores] != kuberneteslive.WarningForbiddenResource {
		t.Fatalf("gaps = %v, want only clustersecretstores forbidden_resource", gaps)
	}
	got := providersByName(t, out)
	if len(got) != len(wantStoreProviders) {
		t.Fatalf("collected %d ExternalSecrets, want all %d despite the forbidden store list", len(got), len(wantStoreProviders))
	}
	if got["orders-db"] != "aws" || got["pick-namespaced"] != "vault" {
		t.Fatalf("namespaced providers = %v, want orders-db aws and pick-namespaced vault", got)
	}
	if got["cluster-db"] != "" || got["pick-cluster"] != "" {
		t.Fatalf("cluster providers = %q, %q; want empty when ClusterSecretStores are forbidden", got["cluster-db"], got["pick-cluster"])
	}
}

// TestStoreProviderPartialStoreListLeavesMissingStoresEmpty proves a store
// list that fails after its first page resolves only the stores it saw and
// records a partial_list gap.
func TestStoreProviderPartialStoreListLeavesMissingStoresEmpty(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, storeGroupVersions())
	dynamicClient := newOptionalDynamic(
		storeExternalSecret("shop", "orders-db", storeRef("aws-store", ""), nil),
		storeExternalSecret("shop", "vault-app", storeRef("vault-store", ""), nil),
	)
	adapter := NewAdapter(client, WithDynamicClient(dynamicClient))
	adapter.dynamic = pagingDynamic{
		Interface: dynamicClient,
		gvr:       schema.GroupVersionResource{Group: "external-secrets.io", Version: "v1", Resource: "secretstores"},
		page: func(opts metav1.ListOptions) (*unstructured.UnstructuredList, error) {
			if opts.Continue != "" {
				return nil, errors.New("stream reset")
			}
			first, _ := secretStore("shop", "aws-store", canaryAWSProvider()).(*unstructured.Unstructured)
			list := &unstructured.UnstructuredList{Items: []unstructured.Unstructured{*first}}
			list.SetContinue("page-2")
			return list, nil
		},
	}
	out := listOptional(t, adapter)
	if gaps := gapsByScope(out.Gaps); len(gaps) != 1 || gaps[kuberneteslive.ResourceScopeSecretStores] != kuberneteslive.WarningPartialList {
		t.Fatalf("gaps = %v, want secretstores partial_list", gaps)
	}
	got := providersByName(t, out)
	if got["orders-db"] != "aws" || got["vault-app"] != "" {
		t.Fatalf("providers = %v, want orders-db aws and vault-app empty", got)
	}
}

// TestStoreProviderKeepsExistingProvider proves a SecretProviderClass, whose
// provider is its own spec.provider string, is never overwritten by store
// resolution.
func TestStoreProviderKeepsExistingProvider(t *testing.T) {
	t.Parallel()

	adapter, _ := canaryAdapter(t, fake.NewClientset())
	out := listOptional(t, adapter)
	seen := 0
	for _, binding := range out.ExternalSecrets {
		switch binding.SourceKind {
		case "SecretProviderClass":
			if binding.Provider != "aws" {
				t.Errorf("SecretProviderClass provider = %q, want its own aws", binding.Provider)
			}
			seen++
		case "ExternalSecret":
			if binding.Meta.Name == "checkout-db" && binding.Provider != "aws" {
				t.Errorf("checkout-db provider = %q, want aws from ClusterSecretStore aws-sm", binding.Provider)
			}
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("saw %d bindings, want the ExternalSecret and the SecretProviderClass", seen)
	}
}

// TestStoreProviderStoreListTransportErrorIsHard proves a non-Forbidden
// first-page failure on a store list fails the claim so it retries, the same
// rule every optional family follows, instead of committing a snapshot that
// silently lost every provider.
func TestStoreProviderStoreListTransportErrorIsHard(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, storeGroupVersions())
	dynamicClient := newOptionalDynamic(storeResolutionCRDs()...)
	dynamicClient.PrependReactor("list", "secretstores", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("connection reset")
	})
	_, err := NewAdapter(client, WithDynamicClient(dynamicClient)).ListOptionalResources(context.Background())
	if err == nil || !strings.Contains(err.Error(), "secretstores") {
		t.Fatalf("ListOptionalResources() error = %v, want the secretstores list failure", err)
	}
}
