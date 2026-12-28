// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"fmt"
	"sort"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// platformResourcesJSON is the optional platform_resources block of a
// target: a switch per platform controller family. Every family defaults to
// on, so an absent block, an absent member, or a null member collects it when
// the cluster serves its CRDs. Set a member to false to skip the family
// without any discovery or list call. The fields are fixed; an unknown
// family or a non-boolean value fails config decode closed.
type platformResourcesJSON struct {
	ArgoCD     *bool `json:"argocd"`
	Crossplane *bool `json:"crossplane"`
	Karpenter  *bool `json:"karpenter"`
	Grafana    *bool `json:"grafana"`
	// CrossplaneManagedResources is the explicit allowlist of Crossplane
	// managed resources ("<group>/<resource>", for example
	// "iam.aws.upbound.io/roles") the collector may read with a bounded
	// GET when a Composite references one. It defaults to empty, which
	// makes zero managed-resource calls: nothing under *.upbound.io is
	// ever listed, and a managed resource is fetched only when the
	// operator names it here. A malformed or platform-denied entry fails
	// config decode closed.
	CrossplaneManagedResources []string `json:"crossplane_managed_resources"`
}

// crossplaneManagedResources validates and normalizes the managed-resource
// allowlist: every entry must satisfy
// kuberneteslive.ValidateCrossplaneManagedResource. The result is
// deduplicated and sorted. A rejection names only the config path, never
// the offending entry, because an operator value can be a pasted
// credential.
func (p *platformResourcesJSON) crossplaneManagedResources() ([]string, error) {
	if p == nil || len(p.CrossplaneManagedResources) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(p.CrossplaneManagedResources))
	out := make([]string, 0, len(p.CrossplaneManagedResources))
	for _, entry := range p.CrossplaneManagedResources {
		normalized, err := kuberneteslive.ValidateCrossplaneManagedResource(entry)
		if err != nil {
			return nil, fmt.Errorf("platform_resources.crossplane_managed_resources entries must be platform-accepted <group>/<resource> values")
		}
		if _, dup := seen[normalized]; dup {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	sort.Strings(out)
	return out, nil
}

// disabled returns the families switched off, in sorted order.
func (p *platformResourcesJSON) disabled() []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, member := range []struct {
		family string
		on     *bool
	}{
		{kuberneteslive.PlatformFamilyArgoCD, p.ArgoCD},
		{kuberneteslive.PlatformFamilyCrossplane, p.Crossplane},
		{kuberneteslive.PlatformFamilyGrafana, p.Grafana},
		{kuberneteslive.PlatformFamilyKarpenter, p.Karpenter},
	} {
		if member.on != nil && !*member.on {
			out = append(out, member.family)
		}
	}
	return out
}
