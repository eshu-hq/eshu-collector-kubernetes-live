// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"errors"
	"fmt"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// Optional CRD collection (eshu-hq/eshu-collector-kubernetes-live#40).
//
// Each optional family is probed with one per-group-version discovery lookup
// (ServerResourcesForGroupVersionWithContext, so a cancelled claim stops
// discovery too), in preference order. The first version
// that serves the resource is listed with the dynamic client and the others
// are never listed, so an External Secrets Operator serving both v1 and
// v1beta1 is collected once, at v1. Outcomes:
//
//   - not served at any version (NotFound, or the group-version lacks the
//     resource): absent, skipped silently with no warning and no gap;
//   - discovery Forbidden, or a Forbidden list: a forbidden_resource gap;
//   - a failed group discovery (discovery.ErrGroupDiscoveryFailed, or a 503
//     from a broken aggregated APIService): a discovery_failed gap for that
//     family only; every other family still collects;
//   - any other discovery error (a transport failure, a cancelled context):
//     a hard error, so the claim retries instead of committing a snapshot
//     that silently lost every CRD.
//
// SecretStores and ClusterSecretStores follow the same rules but are listed
// only when an ExternalSecret needs its provider resolved, and only their
// top-level spec.provider key name is read (optional_stores.go).
//
// Like the rest of the adapter this file never calls the Secrets API.

// groupVersionDiscoverer is the one discovery call the optional probe makes.
type groupVersionDiscoverer interface {
	ServerResourcesForGroupVersion(groupVersion string) (*metav1.APIResourceList, error)
}

// contextGroupVersionDiscoverer is the context-aware form of the probe's
// discovery call. *discovery.DiscoveryClient and the client-go fake implement
// it; the probe falls back to groupVersionDiscoverer only for a discoverer
// that does not.
type contextGroupVersionDiscoverer interface {
	ServerResourcesForGroupVersionWithContext(ctx context.Context, groupVersion string) (*metav1.APIResourceList, error)
}

// The production discoverer (kubernetes.Clientset.Discovery()) must take the
// context-aware path.
var _ contextGroupVersionDiscoverer = (*discovery.DiscoveryClient)(nil)

// optionalFamily is one optional CRD resource and its versions in preference
// order.
type optionalFamily struct {
	scope    string
	group    string
	versions []string
	resource string
}

// Optional families in collection order. Gateways precede the routes that
// resolve their parent class, addresses, and listener certificate names.
var (
	familyExternalSecrets       = optionalFamily{kuberneteslive.ResourceScopeExternalSecrets, "external-secrets.io", []string{"v1", "v1beta1"}, "externalsecrets"}
	familySecretProviderClasses = optionalFamily{kuberneteslive.ResourceScopeSecretProviderClasses, "secrets-store.csi.x-k8s.io", []string{"v1"}, "secretproviderclasses"}
	familyGateways              = optionalFamily{kuberneteslive.ResourceScopeGateways, gatewayAPIGroup, []string{"v1"}, "gateways"}
	familyHTTPRoutes            = optionalFamily{kuberneteslive.ResourceScopeHTTPRoutes, gatewayAPIGroup, []string{"v1"}, "httproutes"}
	familyGRPCRoutes            = optionalFamily{kuberneteslive.ResourceScopeGRPCRoutes, gatewayAPIGroup, []string{"v1"}, "grpcroutes"}
	familyArgoApplications      = optionalFamily{kuberneteslive.ResourceScopeArgoApplications, "argoproj.io", []string{"v1alpha1"}, "applications"}
	familyArgoApplicationSets   = optionalFamily{kuberneteslive.ResourceScopeArgoApplicationSets, "argoproj.io", []string{"v1alpha1"}, "applicationsets"}
	familyFluxKustomizations    = optionalFamily{kuberneteslive.ResourceScopeFluxKustomizations, "kustomize.toolkit.fluxcd.io", []string{"v1"}, "kustomizations"}
	familyFluxHelmReleases      = optionalFamily{kuberneteslive.ResourceScopeFluxHelmReleases, "helm.toolkit.fluxcd.io", []string{"v2"}, "helmreleases"}
)

// gatewayAPIGroup is the Gateway API group.
const gatewayAPIGroup = "gateway.networking.k8s.io"

// optionalRun carries one ListOptionalResources call's discovery cache and
// accumulated result.
type optionalRun struct {
	adapter   *Adapter
	discovery groupVersionDiscoverer
	cache     map[string]gvLookup
	out       kuberneteslive.OptionalResources
	// pending are the ExternalSecrets awaiting store provider resolution
	// (optional_stores.go).
	pending []pendingProvider
	// managed accumulates Composite managed-resource references for the
	// bounded GET pass (optional_platform_managed.go). Nil until the
	// first Composite is noted with a non-empty operator allowlist.
	managed *managedRunState
}

// gvLookup is one cached discovery answer.
type gvLookup struct {
	list *metav1.APIResourceList
	err  error
}

// ListOptionalResources discovers and lists the optional CRD families.
func (a *Adapter) ListOptionalResources(ctx context.Context) (kuberneteslive.OptionalResources, error) {
	if a.dynamic == nil {
		return kuberneteslive.OptionalResources{}, errors.New("optional CRD collection requires a dynamic client (WithDynamicClient)")
	}
	run := &optionalRun{adapter: a, discovery: a.discovery, cache: map[string]gvLookup{}}
	if run.discovery == nil {
		run.discovery = a.clientset.Discovery()
	}
	steps := []func(context.Context) error{
		run.collectExternalSecrets,
		run.resolveExternalSecretProviders,
		run.collectSecretProviderClasses,
		run.collectGatewayRoutes,
		run.collectGitOpsApplications,
		run.collectPlatformResources,
	}
	for _, step := range steps {
		if err := step(ctx); err != nil {
			return kuberneteslive.OptionalResources{}, err
		}
	}
	return run.out, nil
}

// list resolves family through discovery and, when it is served, lists every
// object, handing each one to each with the served version as its page
// arrives. Mapping per page, like the core families, keeps only one raw page
// of custom resources (Argo Application status can be large) in memory.
func (r *optionalRun) list(ctx context.Context, family optionalFamily, each func(version string, item *unstructured.Unstructured)) error {
	version, outcome, err := r.resolve(ctx, family)
	if err != nil {
		return err
	}
	gv := family.group + "/" + version
	if outcome != kuberneteslive.OptionalProbeServed {
		r.probe(family, gv, outcome)
		return nil
	}
	resource := r.adapter.dynamic.Resource(schema.GroupVersionResource{Group: family.group, Version: version, Resource: family.resource})
	partial, reason, err := r.adapter.paginateOptional(ctx, func(opts metav1.ListOptions) (string, error) {
		page, err := resource.Namespace(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range page.Items {
			each(version, &page.Items[i])
		}
		return page.GetContinue(), nil
	})
	if err != nil {
		return fmt.Errorf("list %s: %w", gv+"/"+family.resource, err)
	}
	if partial {
		r.gap(family, reason)
		outcome = kuberneteslive.OptionalProbePartial
		if reason == kuberneteslive.WarningForbiddenResource {
			outcome = kuberneteslive.OptionalProbeForbidden
		}
	}
	r.probe(family, gv, outcome)
	return nil
}

// resolve returns the first preferred version serving family, or an absent,
// forbidden, or discovery_failed outcome (recording the gap for the latter
// two). The returned version is the one the outcome is about: the served
// version, the version whose discovery was forbidden or failed, or the first
// preferred version when the family is absent everywhere.
func (r *optionalRun) resolve(ctx context.Context, family optionalFamily) (string, string, error) {
	for _, version := range family.versions {
		lookup, err := r.lookup(ctx, family.group+"/"+version)
		if err != nil {
			return "", "", fmt.Errorf("discover %s/%s: %w", family.group, version, err)
		}
		switch {
		case lookup.err == nil:
			if servesResource(lookup.list, family.resource) {
				return version, kuberneteslive.OptionalProbeServed, nil
			}
		case apierrors.IsNotFound(lookup.err):
		case apierrors.IsForbidden(lookup.err):
			r.gap(family, kuberneteslive.WarningForbiddenResource)
			return version, kuberneteslive.OptionalProbeForbidden, nil
		case discovery.IsGroupDiscoveryFailedError(lookup.err), apierrors.IsServiceUnavailable(lookup.err):
			r.gap(family, kuberneteslive.WarningDiscoveryFailed)
			return version, kuberneteslive.OptionalProbeDiscoveryFailed, nil
		default:
			return "", "", fmt.Errorf("discover %s/%s: %w", family.group, version, lookup.err)
		}
	}
	return family.versions[0], kuberneteslive.OptionalProbeAbsent, nil
}

// lookup returns the cached discovery answer for gv, asking once per run. A
// cancelled or expired ctx returns its error before the cache or any
// discovery call is consulted, and is never cached.
func (r *optionalRun) lookup(ctx context.Context, gv string) (gvLookup, error) {
	if err := ctx.Err(); err != nil {
		return gvLookup{}, err
	}
	if cached, ok := r.cache[gv]; ok {
		return cached, nil
	}
	var list *metav1.APIResourceList
	var err error
	if withContext, ok := r.discovery.(contextGroupVersionDiscoverer); ok {
		list, err = withContext.ServerResourcesForGroupVersionWithContext(ctx, gv)
	} else {
		list, err = r.discovery.ServerResourcesForGroupVersion(gv)
	}
	r.cache[gv] = gvLookup{list: list, err: err}
	return r.cache[gv], nil
}

// servesResource reports whether list names resource (not a subresource).
func servesResource(list *metav1.APIResourceList, resource string) bool {
	if list == nil {
		return false
	}
	for _, served := range list.APIResources {
		if served.Name == resource {
			return true
		}
	}
	return false
}

func (r *optionalRun) gap(family optionalFamily, reason string) {
	r.out.Gaps = append(r.out.Gaps, kuberneteslive.OptionalResourceGap{ResourceScope: family.scope, Reason: reason})
}

func (r *optionalRun) probe(family optionalFamily, gv, outcome string) {
	r.out.Probes = append(r.out.Probes, kuberneteslive.OptionalResourceProbe{ResourceScope: family.scope, GroupVersion: gv, Outcome: outcome})
}

// unstructuredMeta maps an unstructured object's metadata into the neutral
// view through objectMeta, so annotations pass the identity allowlist.
func unstructuredMeta(group, version, resource string, u *unstructured.Unstructured) kuberneteslive.ObjectMeta {
	meta := metav1.ObjectMeta{
		Namespace:       u.GetNamespace(),
		Name:            u.GetName(),
		UID:             u.GetUID(),
		ResourceVersion: u.GetResourceVersion(),
		Labels:          u.GetLabels(),
		Annotations:     u.GetAnnotations(),
		OwnerReferences: u.GetOwnerReferences(),
	}
	return objectMeta(group, version, resource, meta)
}

// nestedString reads a string field; a missing or mistyped field is "".
func nestedString(obj map[string]any, fields ...string) string {
	value, _, err := unstructured.NestedString(obj, fields...)
	if err != nil {
		return ""
	}
	return value
}

// nestedMaps reads a list of objects; missing, mistyped, or non-object
// elements are skipped so one malformed CR never fails the snapshot.
func nestedMaps(obj map[string]any, fields ...string) []map[string]any {
	raw, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if err != nil || !found {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(list))
	for _, element := range list {
		if object, ok := element.(map[string]any); ok {
			out = append(out, object)
		}
	}
	return out
}

// nestedStrings reads a list of strings, skipping non-string elements.
func nestedStrings(obj map[string]any, fields ...string) []string {
	raw, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if err != nil || !found {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(list))
	for _, element := range list {
		if value, ok := element.(string); ok {
			out = append(out, value)
		}
	}
	return out
}

// nestedMap reads an object field; missing or mistyped is nil.
func nestedMap(obj map[string]any, fields ...string) map[string]any {
	raw, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if err != nil || !found {
		return nil
	}
	object, _ := raw.(map[string]any)
	return object
}

// nestedInt32 reads an integer field; missing, mistyped, or out-of-range is
// nil.
func nestedInt32(obj map[string]any, fields ...string) *int32 {
	raw, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if err != nil || !found {
		return nil
	}
	var value int64
	switch typed := raw.(type) {
	case int64:
		value = typed
	case int32:
		value = int64(typed)
	case int:
		value = int64(typed)
	case float64:
		if typed != float64(int64(typed)) {
			return nil
		}
		value = int64(typed)
	default:
		return nil
	}
	if value < -1<<31 || value > 1<<31-1 {
		return nil
	}
	out := int32(value)
	return &out
}

// conditionReason returns the reason of the status condition of conditionType
// (never its free-text message), falling back to its status.
func conditionReason(obj map[string]any, conditionType string) string {
	for _, condition := range nestedMaps(obj, "status", "conditions") {
		if nestedString(condition, "type") != conditionType {
			continue
		}
		if reason := nestedString(condition, "reason"); reason != "" {
			return reason
		}
		return nestedString(condition, "status")
	}
	return ""
}
