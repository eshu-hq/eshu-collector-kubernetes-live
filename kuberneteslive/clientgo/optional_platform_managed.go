// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"fmt"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// Bounded Crossplane managed-resource GET collection.
//
// A Composite names the managed resources it composed in
// spec.resourceRefs (Crossplane v1) or spec.crossplane.resourceRefs
// (Crossplane v2). Reading one referenced managed resource by name is
// what joins the Composite to the cloud resource behind it: for an
// Upbound AWS IAM Role, status.atProvider.arn is the ARN the graph can
// correlate. Nothing here ever lists or watches a managed resource: a
// cloud provider installs hundreds of *.upbound.io kinds, so the only
// bounded read is a GET of a name a Composite already declared, and only
// when the operator allowlisted that group/resource
// (WithCrossplaneManagedResources). The default allowlist is empty and
// makes zero calls.
//
// The read is metadata-only like every other platform family: identity,
// labels, condition type/status/reason, and the single
// status.atProvider.arn leaf (fillManagedResource). A forbidden, missing,
// or over-cap reference degrades to a scoped coverage gap plus a skip
// counter; it never fails the scan.

const (
	// maxManagedRefsPerComposite bounds the references followed from one
	// Composite.
	maxManagedRefsPerComposite = 32
	// maxManagedRefsPerScan bounds the unique references fetched in one
	// run.
	maxManagedRefsPerScan = 256
)

// managedScope labels every managed-resource gap with the closed scope.
var managedScope = optionalFamily{scope: kuberneteslive.ResourceScopeCrossplaneManagedResources}

// managedRef is one parsed Composite resourceRefs entry.
type managedRef struct {
	group     string
	version   string
	kind      string
	name      string
	namespace string
}

// managedRunState accumulates one run's references and outcome counters.
type managedRunState struct {
	stats           kuberneteslive.CrossplaneManagedResourceStats
	refs            []managedRef
	seen            map[managedRef]struct{}
	warnedForbidden bool
	warnedPartial   bool
}

func (s *managedRunState) skip(reason string) {
	if s.stats.Skipped == nil {
		s.stats.Skipped = map[string]int{}
	}
	s.stats.Skipped[reason]++
}

// noteManagedRefs records one Composite's managed-resource references from
// both the Crossplane v1 and v2 spec paths. It is a no-op when the
// operator allowlist is empty. References past the per-Composite cap are
// counted and dropped; the rest are deduplicated across Composites in
// first-seen order.
func (r *optionalRun) noteManagedRefs(obj map[string]any) {
	if len(r.adapter.crossplaneManaged) == 0 {
		return
	}
	if r.managed == nil {
		r.managed = &managedRunState{seen: map[managedRef]struct{}{}}
	}
	raw := append(nestedMaps(obj, "spec", "resourceRefs"), nestedMaps(obj, "spec", "crossplane", "resourceRefs")...)
	r.managed.stats.RefsSeen += len(raw)
	for i, entry := range raw {
		if i >= maxManagedRefsPerComposite {
			r.managed.skip(kuberneteslive.ManagedResourceSkipCapExceeded)
			r.managedPartialGap()
			continue
		}
		ref, ok := parseManagedRef(entry)
		if !ok {
			r.managed.skip(kuberneteslive.ManagedResourceSkipInvalidRef)
			continue
		}
		if _, dup := r.managed.seen[ref]; dup {
			continue
		}
		r.managed.seen[ref] = struct{}{}
		r.managed.refs = append(r.managed.refs, ref)
	}
}

// parseManagedRef parses one {apiVersion, kind, name, namespace?} entry. A
// core apiVersion ("v1") or a missing field cannot name a managed
// resource, so it is refused here instead of costing a discovery call.
func parseManagedRef(entry map[string]any) (managedRef, bool) {
	apiVersion := strings.TrimSpace(nestedString(entry, "apiVersion"))
	kind := strings.TrimSpace(nestedString(entry, "kind"))
	name := strings.TrimSpace(nestedString(entry, "name"))
	group, version, found := strings.Cut(apiVersion, "/")
	if !found || group == "" || version == "" || strings.Contains(version, "/") || kind == "" || name == "" {
		return managedRef{}, false
	}
	return managedRef{
		group:     strings.ToLower(group),
		version:   version,
		kind:      kind,
		name:      name,
		namespace: strings.TrimSpace(nestedString(entry, "namespace")),
	}, true
}

// collectManagedResources fetches every noted reference that the operator
// allowlisted, by GET only, up to the per-scan cap.
func (r *optionalRun) collectManagedResources(ctx context.Context) error {
	if r.managed == nil {
		return nil
	}
	r.out.ManagedResources = &r.managed.stats
	refs := r.managed.refs
	if len(refs) > maxManagedRefsPerScan {
		for range refs[maxManagedRefsPerScan:] {
			r.managed.skip(kuberneteslive.ManagedResourceSkipCapExceeded)
		}
		r.managedPartialGap()
		refs = refs[:maxManagedRefsPerScan]
	}
	for _, ref := range refs {
		if err := r.fetchManagedResource(ctx, ref); err != nil {
			return err
		}
	}
	return nil
}

// fetchManagedResource resolves one reference's Kind through the cached
// discovery answer, checks the allowlist and the platform rules, and reads
// the object with a single GET. Every refusal or API denial is a skip
// counter plus (once per run) a scoped gap; only a cancelled context
// returns an error.
func (r *optionalRun) fetchManagedResource(ctx context.Context, ref managedRef) error {
	served, outcome, err := r.servedResource(ctx, ref)
	if err != nil {
		return err
	}
	if outcome != "" {
		r.managed.skip(outcome)
		return nil
	}
	resource := served.Name
	if !r.adapter.managedResourceAllowed(ref.group, resource) {
		r.managed.skip(kuberneteslive.ManagedResourceSkipNotAllowlisted)
		return nil
	}
	if _, err := kuberneteslive.ResolvePlatformKind(kuberneteslive.PlatformFamilyCrossplane, ref.group, resource, ref.kind); err != nil {
		r.managed.skip(kuberneteslive.ManagedResourceSkipInvalidRef)
		return nil
	}
	if served.Namespaced && ref.namespace == "" {
		r.managed.skip(kuberneteslive.ManagedResourceSkipInvalidRef)
		return nil
	}
	gvr := schema.GroupVersionResource{Group: ref.group, Version: ref.version, Resource: resource}
	getter := r.adapter.dynamic.Resource(gvr)
	var item *unstructured.Unstructured
	if served.Namespaced {
		item, err = getter.Namespace(ref.namespace).Get(ctx, ref.name, metav1.GetOptions{})
	} else {
		item, err = getter.Get(ctx, ref.name, metav1.GetOptions{})
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		switch {
		case apierrors.IsForbidden(err):
			r.managed.skip(kuberneteslive.ManagedResourceSkipForbidden)
			r.managedForbiddenGap()
		case apierrors.IsNotFound(err):
			r.managed.skip(kuberneteslive.ManagedResourceSkipNotFound)
			r.managedPartialGap()
		default:
			r.managed.skip(kuberneteslive.ManagedResourceSkipFetchFailed)
			r.managedPartialGap()
		}
		return nil
	}
	object := kuberneteslive.PlatformResourceObject{
		Meta:       unstructuredMeta(ref.group, ref.version, resource, item),
		Family:     kuberneteslive.PlatformFamilyCrossplane,
		Kind:       ref.kind,
		Conditions: platformConditions(item.Object),
	}
	fillManagedResource(&object, item.Object)
	r.managed.stats.Fetched++
	if len(object.CorrelationAnchors) > 0 {
		r.managed.stats.ARNAnchored++
	}
	r.out.PlatformResources = append(r.out.PlatformResources, object)
	return nil
}

// servedResource returns the discovery entry serving ref's Kind. outcome
// is a ManagedResourceSkip* reason when the reference cannot be resolved.
func (r *optionalRun) servedResource(ctx context.Context, ref managedRef) (metav1.APIResource, string, error) {
	lookup, err := r.lookup(ctx, ref.group+"/"+ref.version)
	if err != nil {
		return metav1.APIResource{}, "", fmt.Errorf("discover %s/%s: %w", ref.group, ref.version, err)
	}
	switch {
	case lookup.err == nil:
	case apierrors.IsForbidden(lookup.err):
		r.managedForbiddenGap()
		return metav1.APIResource{}, kuberneteslive.ManagedResourceSkipForbidden, nil
	case apierrors.IsNotFound(lookup.err):
		return metav1.APIResource{}, kuberneteslive.ManagedResourceSkipInvalidRef, nil
	case discovery.IsGroupDiscoveryFailedError(lookup.err), apierrors.IsServiceUnavailable(lookup.err):
		r.managedPartialGap()
		return metav1.APIResource{}, kuberneteslive.ManagedResourceSkipFetchFailed, nil
	default:
		r.managedPartialGap()
		return metav1.APIResource{}, kuberneteslive.ManagedResourceSkipFetchFailed, nil
	}
	if lookup.list != nil {
		for _, served := range lookup.list.APIResources {
			if served.Kind == ref.kind && !strings.Contains(served.Name, "/") {
				return served, "", nil
			}
		}
	}
	return metav1.APIResource{}, kuberneteslive.ManagedResourceSkipInvalidRef, nil
}

func (r *optionalRun) managedForbiddenGap() {
	if r.managed != nil && !r.managed.warnedForbidden {
		r.managed.warnedForbidden = true
		r.gap(managedScope, kuberneteslive.WarningForbiddenResource)
	}
}

func (r *optionalRun) managedPartialGap() {
	if r.managed != nil && !r.managed.warnedPartial {
		r.managed.warnedPartial = true
		r.gap(managedScope, kuberneteslive.WarningPartialList)
	}
}
