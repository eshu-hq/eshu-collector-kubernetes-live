// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"regexp"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// ExternalSecret provider resolution from SecretStore and ClusterSecretStore
// metadata (eshu-hq/eshu-collector-kubernetes-live#45).
//
// An ExternalSecret names its store (spec.secretStoreRef, and optionally a
// per-entry sourceRef.storeRef) but not the provider behind it. The provider
// is the single top-level key of the store's spec.provider ("aws", "vault",
// "gcpsm", ...). Only that key NAME is read: every value under
// spec.provider (regions, role ARNs, auth blocks, secret refs, CA bundles,
// server URLs, tokens) is never read, copied, logged, or emitted, and store
// labels, annotations, and status are not mapped at all.
//
// Stores are listed only for the kinds some ExternalSecret needs, with the
// same discovery, version preference, and gap handling as every optional
// family: an unserved store kind is silent, a forbidden or partial list is a
// scoped gap. Any doubt leaves Provider empty, so downstream bridges fail
// closed instead of matching a bare remote key against the wrong provider.

// Store kinds an ExternalSecret secretStoreRef may name; an omitted kind is
// SecretStore, as the operator defaults it.
const (
	storeKindSecretStore        = "SecretStore"
	storeKindClusterSecretStore = "ClusterSecretStore"
)

var (
	familySecretStores        = optionalFamily{kuberneteslive.ResourceScopeSecretStores, "external-secrets.io", []string{"v1", "v1beta1"}, "secretstores"}
	familyClusterSecretStores = optionalFamily{kuberneteslive.ResourceScopeClusterSecretStores, "external-secrets.io", []string{"v1", "v1beta1"}, "clustersecretstores"}
)

// providerKeyPattern is the shape of an External Secrets provider key after
// lowercasing (aws, azurekv, gcpsm, onepasswordsdk, ...). A key of any other
// shape fails closed, so no free-form string under spec.provider can reach a
// fact even if a store's schema were not pruned.
var providerKeyPattern = regexp.MustCompile(`^[a-z][a-z0-9]{0,31}$`)

// storeKey identifies one store. Namespace is empty for a
// ClusterSecretStore.
type storeKey struct {
	kind, namespace, name string
}

// pendingProvider is one ExternalSecret whose provider must come from the
// stores it names. reason is set when the references alone already fail
// closed.
type pendingProvider struct {
	index  int
	stores []storeKey
	reason string
}

// queueProviderResolution records the stores the ExternalSecret at index
// names, for resolveExternalSecretProviders.
func (r *optionalRun) queueProviderResolution(index int, namespace string, obj map[string]any) {
	stores, reason := externalSecretStores(namespace, obj)
	if len(stores) == 0 && reason == "" {
		return
	}
	r.pending = append(r.pending, pendingProvider{index: index, stores: stores, reason: reason})
}

// externalSecretStores returns every store an ExternalSecret reads from: the
// top-level secretStoreRef and each data or dataFrom sourceRef.storeRef. A
// generator source, an unknown kind, or a nameless store reference returns
// ProviderResolutionUnsupportedRef.
func externalSecretStores(namespace string, obj map[string]any) ([]storeKey, string) {
	var refs []map[string]any
	if top := nestedMap(obj, "spec", "secretStoreRef"); top != nil {
		refs = append(refs, top)
	}
	var entries []map[string]any
	entries = append(entries, nestedMaps(obj, "spec", "data")...)
	entries = append(entries, nestedMaps(obj, "spec", "dataFrom")...)
	for _, entry := range entries {
		source := nestedMap(entry, "sourceRef")
		if source == nil {
			continue
		}
		if nestedMap(source, "generatorRef") != nil {
			return nil, kuberneteslive.ProviderResolutionUnsupportedRef
		}
		if ref := nestedMap(source, "storeRef"); ref != nil {
			refs = append(refs, ref)
		}
	}
	seen := make(map[storeKey]struct{}, len(refs))
	stores := make([]storeKey, 0, len(refs))
	for _, ref := range refs {
		key, ok := storeKeyFor(namespace, ref)
		if !ok {
			return nil, kuberneteslive.ProviderResolutionUnsupportedRef
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		stores = append(stores, key)
	}
	return stores, ""
}

// storeKeyFor maps one store reference. A SecretStore is namespaced to the
// ExternalSecret; a ClusterSecretStore is cluster-wide.
func storeKeyFor(namespace string, ref map[string]any) (storeKey, bool) {
	name := strings.TrimSpace(nestedString(ref, "name"))
	if name == "" {
		return storeKey{}, false
	}
	switch kind := strings.TrimSpace(nestedString(ref, "kind")); kind {
	case "", storeKindSecretStore:
		return storeKey{kind: storeKindSecretStore, namespace: namespace, name: name}, true
	case storeKindClusterSecretStore:
		return storeKey{kind: storeKindClusterSecretStore, name: name}, true
	default:
		return storeKey{}, false
	}
}

// resolveExternalSecretProviders lists the store kinds the pending
// ExternalSecrets need and sets each one's Provider when every store it names
// was found and names the same provider.
func (r *optionalRun) resolveExternalSecretProviders(ctx context.Context) error {
	if len(r.pending) == 0 {
		return nil
	}
	need := map[string]bool{}
	for _, pending := range r.pending {
		for _, store := range pending.stores {
			need[store.kind] = true
		}
	}
	providers := map[storeKey]string{}
	for _, step := range []struct {
		kind   string
		family optionalFamily
	}{
		{storeKindSecretStore, familySecretStores},
		{storeKindClusterSecretStore, familyClusterSecretStores},
	} {
		if !need[step.kind] {
			continue
		}
		if err := r.listStoreProviders(ctx, step.kind, step.family, providers); err != nil {
			return err
		}
	}
	r.out.ProviderResolutions = make(map[string]int, 4)
	for _, pending := range r.pending {
		provider, outcome := resolveProvider(pending, providers)
		r.out.ProviderResolutions[outcome]++
		r.out.ExternalSecrets[pending.index].Provider = provider
	}
	return nil
}

// listStoreProviders lists one store kind into providers, keeping only each
// store's namespace, name, and top-level provider key.
func (r *optionalRun) listStoreProviders(ctx context.Context, kind string, family optionalFamily, providers map[storeKey]string) error {
	return r.list(ctx, family, func(_ string, item *unstructured.Unstructured) {
		key := storeKey{kind: kind, name: item.GetName()}
		if kind == storeKindSecretStore {
			key.namespace = item.GetNamespace()
		}
		providers[key] = secretStoreProvider(item.Object)
	})
}

// resolveProvider returns the provider and outcome for one pending
// ExternalSecret.
func resolveProvider(pending pendingProvider, providers map[storeKey]string) (string, string) {
	if pending.reason != "" {
		return "", pending.reason
	}
	resolved := ""
	for _, store := range pending.stores {
		provider, found := providers[store]
		switch {
		case !found:
			return "", kuberneteslive.ProviderResolutionStoreNotFound
		case provider == "":
			return "", kuberneteslive.ProviderResolutionProviderAmbiguous
		case resolved != "" && provider != resolved:
			return "", kuberneteslive.ProviderResolutionMixedStores
		}
		resolved = provider
	}
	return resolved, kuberneteslive.ProviderResolutionResolved
}

// secretStoreProvider returns the single top-level key of a store's
// spec.provider, lowercased, or "" when there are zero or several keys or the
// key does not match the lowercase alphanumeric provider key shape
// (^[a-z][a-z0-9]{0,31}$). It iterates key names only and never reads a value
// under spec.provider.
func secretStoreProvider(obj map[string]any) string {
	provider := nestedMap(obj, "spec", "provider")
	if len(provider) != 1 {
		return ""
	}
	for key := range provider {
		name := strings.ToLower(strings.TrimSpace(key))
		if providerKeyPattern.MatchString(name) {
			return name
		}
	}
	return ""
}
