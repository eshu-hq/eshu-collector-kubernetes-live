// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"fmt"
	"sort"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/discovery"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// Crossplane resources that no fixed GVR names: ProviderConfigs live in each
// provider's own API group, and Claims and composite resources live in the
// group an XRD declares.
//
// Both are bounded. A ProviderConfig is only looked for in a provider
// group: one label before .upbound.io or .crossplane.io (aws.upbound.io,
// kubernetes.crossplane.io), or that label followed by .m for the namespaced
// Crossplane v2 form (aws.m.upbound.io). Provider-family API groups such as
// ec2.aws.upbound.io serve managed resources and never a ProviderConfig, so
// probing the hundreds of them a cloud provider installs would cost a
// discovery call each for nothing. Claims and composite resources come only
// from XRDs, and every XRD-declared resource passes the same acceptance
// rules the reducer applies (kuberneteslive.ResolvePlatformKind) before any
// discovery or list call: an XRD naming secrets, a built-in group, or an
// invalid Kind is never listed and shows up as a rejected probe.

const (
	// maxProviderConfigGroups bounds the provider groups probed in one run.
	maxProviderConfigGroups = 32
	// maxCrossplaneDynamicTargets bounds the XRD-declared resources listed in
	// one run; each costs a discovery lookup and a list.
	maxCrossplaneDynamicTargets = 100
)

// familyXRDs reads CompositeResourceDefinitions to learn which Claim and
// composite resources exist. XRDs themselves are not emitted as facts.
var familyXRDs = optionalFamily{kuberneteslive.ResourceScopeCrossplaneXRDs, "apiextensions.crossplane.io", []string{"v1", "v2"}, "compositeresourcedefinitions"}

// contextGroupLister is the context-aware API group listing call.
type contextGroupLister interface {
	ServerGroupsWithContext(ctx context.Context) (*metav1.APIGroupList, error)
}

// groupLister is the context-free fallback for a discoverer without the
// context-aware call.
type groupLister interface {
	ServerGroups() (*metav1.APIGroupList, error)
}

// The production discoverer must take the context-aware path.
var _ contextGroupLister = (*discovery.DiscoveryClient)(nil)

// providerConfigGroupCandidate reports whether group may serve Crossplane
// ProviderConfigs: it passes the reducer's provider-group rule and has a
// single provider label (optionally followed by .m) before its suffix.
func providerConfigGroupCandidate(group string) bool {
	if !kuberneteslive.PlatformProviderConfigGroup(group) {
		return false
	}
	prefix := group
	for _, suffix := range []string{".upbound.io", ".crossplane.io"} {
		if trimmed, ok := strings.CutSuffix(group, suffix); ok {
			prefix = strings.TrimSuffix(trimmed, ".m")
			break
		}
	}
	return prefix != "" && !strings.Contains(prefix, ".")
}

// serverGroups lists the API groups. ok is false, with no error, when the
// groups cannot be read and the family should be skipped: the discoverer
// cannot list groups, or the identity may not (a forbidden_resource gap) or
// a failed aggregated API breaks the listing (a discovery_failed gap). Any
// other error is returned so the claim retries.
func (r *optionalRun) serverGroups(ctx context.Context, family optionalFamily) ([]metav1.APIGroup, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	var list *metav1.APIGroupList
	var err error
	switch lister := r.discovery.(type) {
	case contextGroupLister:
		list, err = lister.ServerGroupsWithContext(ctx)
	case groupLister:
		list, err = lister.ServerGroups()
	default:
		return nil, false, nil
	}
	switch {
	case err == nil:
		if list == nil {
			return nil, false, nil
		}
		return list.Groups, true, nil
	case apierrors.IsForbidden(err):
		r.gap(family, kuberneteslive.WarningForbiddenResource)
		r.probe(family, "groups", kuberneteslive.OptionalProbeForbidden)
		return nil, false, nil
	case discovery.IsGroupDiscoveryFailedError(err), apierrors.IsServiceUnavailable(err):
		r.gap(family, kuberneteslive.WarningDiscoveryFailed)
		r.probe(family, "groups", kuberneteslive.OptionalProbeDiscoveryFailed)
		return nil, false, nil
	default:
		return nil, false, fmt.Errorf("discover api groups: %w", err)
	}
}

// groupVersions returns a group's versions with the preferred one first and
// the rest in server order.
func groupVersions(group metav1.APIGroup) []string {
	versions := make([]string, 0, len(group.Versions))
	if preferred := group.PreferredVersion.Version; preferred != "" {
		versions = append(versions, preferred)
	}
	for _, version := range group.Versions {
		if version.Version != "" && version.Version != group.PreferredVersion.Version {
			versions = append(versions, version.Version)
		}
	}
	return versions
}

// maybeServes reports whether family could be listed: some version serves
// its resource, or discovery failed in a way r.list records as a gap or
// error. It is false only when every version is plainly absent, which lets a
// group scan skip that group without an absent probe for each one.
func (r *optionalRun) maybeServes(ctx context.Context, family optionalFamily) (bool, error) {
	for _, version := range family.versions {
		lookup, err := r.lookup(ctx, family.group+"/"+version)
		if err != nil {
			return false, fmt.Errorf("discover %s/%s: %w", family.group, version, err)
		}
		switch {
		case lookup.err == nil:
			if servesResource(lookup.list, family.resource) {
				return true, nil
			}
		case apierrors.IsNotFound(lookup.err):
		default:
			return true, nil
		}
	}
	return false, nil
}

// collectProviderConfigs lists ProviderConfigs from every candidate provider
// group the cluster serves.
func (r *optionalRun) collectProviderConfigs(ctx context.Context) error {
	scope := optionalFamily{scope: kuberneteslive.ResourceScopeCrossplaneProviderConfigs, resource: "providerconfigs"}
	groups, ok, err := r.serverGroups(ctx, scope)
	if err != nil || !ok {
		return err
	}
	var candidates []metav1.APIGroup
	for _, group := range groups {
		if providerConfigGroupCandidate(group.Name) {
			candidates = append(candidates, group)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].Name < candidates[j].Name })
	if len(candidates) > maxProviderConfigGroups {
		r.gap(scope, kuberneteslive.WarningPartialList)
		candidates = candidates[:maxProviderConfigGroups]
	}
	for _, group := range candidates {
		versions := groupVersions(group)
		if len(versions) == 0 {
			continue
		}
		family := optionalFamily{kuberneteslive.ResourceScopeCrossplaneProviderConfigs, group.Name, versions, "providerconfigs"}
		if serves, err := r.maybeServes(ctx, family); err != nil {
			return err
		} else if !serves {
			continue
		}
		err := r.list(ctx, family, func(version string, item *unstructured.Unstructured) {
			object := kuberneteslive.PlatformResourceObject{
				Meta:       unstructuredMeta(family.group, version, family.resource, item),
				Family:     kuberneteslive.PlatformFamilyCrossplane,
				Conditions: platformConditions(item.Object),
			}
			fillProviderConfig(&object, item.Object)
			r.out.PlatformResources = append(r.out.PlatformResources, object)
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// dynamicTarget is one Claim or composite resource an XRD declares.
type dynamicTarget struct {
	scope    string
	group    string
	version  string
	resource string
	kind     string
}

// xrdTargets maps one XRD to its composite and Claim targets, split into
// those that pass the platform rules and those refused. The served version is
// the referenceable one when the XRD names it, else the first served one; an
// XRD serving no version yields nothing.
func xrdTargets(obj map[string]any) (accepted, rejected []dynamicTarget) {
	group := strings.TrimSpace(nestedString(obj, "spec", "group"))
	version := ""
	for _, candidate := range nestedMaps(obj, "spec", "versions") {
		served, _, _ := unstructured.NestedBool(candidate, "served")
		if !served {
			continue
		}
		name := strings.TrimSpace(nestedString(candidate, "name"))
		referenceable, _, _ := unstructured.NestedBool(candidate, "referenceable")
		if referenceable {
			version = name
			break
		}
		if version == "" {
			version = name
		}
	}
	if version == "" {
		return nil, nil
	}
	for _, target := range []dynamicTarget{
		{
			scope: kuberneteslive.ResourceScopeCrossplaneComposites, group: group, version: version,
			resource: strings.TrimSpace(nestedString(obj, "spec", "names", "plural")),
			kind:     strings.TrimSpace(nestedString(obj, "spec", "names", "kind")),
		},
		{
			scope: kuberneteslive.ResourceScopeCrossplaneClaims, group: group, version: version,
			resource: strings.TrimSpace(nestedString(obj, "spec", "claimNames", "plural")),
			kind:     strings.TrimSpace(nestedString(obj, "spec", "claimNames", "kind")),
		},
	} {
		if target.resource == "" && target.kind == "" {
			continue
		}
		if _, err := kuberneteslive.ResolvePlatformKind(kuberneteslive.PlatformFamilyCrossplane, target.group, target.resource, target.kind); err != nil {
			rejected = append(rejected, target)
			continue
		}
		accepted = append(accepted, target)
	}
	return accepted, rejected
}

// collectCrossplaneComposites reads the XRDs, then lists the composite and
// Claim resources they declare, in a stable order.
func (r *optionalRun) collectCrossplaneComposites(ctx context.Context) error {
	seen := map[dynamicTarget]struct{}{}
	var targets []dynamicTarget
	err := r.list(ctx, familyXRDs, func(_ string, item *unstructured.Unstructured) {
		accepted, rejected := xrdTargets(item.Object)
		for _, target := range rejected {
			r.probe(optionalFamily{scope: target.scope}, target.group+"/"+target.version, kuberneteslive.OptionalProbeRejected)
		}
		for _, target := range accepted {
			if _, dup := seen[target]; !dup {
				seen[target] = struct{}{}
				targets = append(targets, target)
			}
		}
	})
	if err != nil {
		return err
	}
	sort.Slice(targets, func(i, j int) bool {
		a, b := targets[i], targets[j]
		return a.group+"/"+a.version+"/"+a.resource < b.group+"/"+b.version+"/"+b.resource
	})
	if len(targets) > maxCrossplaneDynamicTargets {
		r.gap(optionalFamily{scope: kuberneteslive.ResourceScopeCrossplaneComposites}, kuberneteslive.WarningPartialList)
		targets = targets[:maxCrossplaneDynamicTargets]
	}
	for _, target := range targets {
		family := optionalFamily{target.scope, target.group, []string{target.version}, target.resource}
		err := r.list(ctx, family, func(version string, item *unstructured.Unstructured) {
			object := kuberneteslive.PlatformResourceObject{
				Meta:       unstructuredMeta(family.group, version, family.resource, item),
				Family:     kuberneteslive.PlatformFamilyCrossplane,
				Kind:       target.kind,
				Conditions: platformConditions(item.Object),
			}
			if target.scope == kuberneteslive.ResourceScopeCrossplaneClaims {
				fillClaim(&object, item.Object)
			} else {
				fillComposite(&object, item.Object)
				r.noteManagedRefs(item.Object)
			}
			r.out.PlatformResources = append(r.out.PlatformResources, object)
		})
		if err != nil {
			return err
		}
	}
	return r.collectManagedResources(ctx)
}
