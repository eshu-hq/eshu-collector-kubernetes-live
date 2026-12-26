// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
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
