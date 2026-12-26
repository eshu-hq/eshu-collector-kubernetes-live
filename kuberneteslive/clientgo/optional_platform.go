// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// Platform controller collection (eshu-hq/eshu-collector-kubernetes-live#48).
//
// Argo CD AppProjects, Crossplane Configurations, ProviderConfigs and
// Claims/XRs, Karpenter NodePools and EC2NodeClasses, and Grafana Operator
// dashboards and folders are collected through the same optional-family
// machinery as every other CRD family (optional.go): a CRD the cluster does
// not serve is skipped silently, a Forbidden discovery or list becomes a
// scoped forbidden_resource gap, and neither stops the other families.
// Each family is on by default and the collector reads exactly what API
// discovery says the cluster serves and the identity may list. An operator
// can switch a family off per target (platform_resources in the activation
// config, WithDisabledPlatformFamilies here); a disabled family is never
// probed or listed.
//
// Only metadata and a small typed summary are read from each object (see
// optional_platform_map.go). Spec blobs, Secret data, dashboard JSON, node
// user data, condition messages, and Argo CD role tokens are never read.
// Like the rest of the adapter this file never calls the Secrets API.
//
// ApplicationSet is deliberately absent: it is collected as
// kubernetes_live.gitops_application (optional_gitops.go).

// Static platform families in collection order. Karpenter lists v1 before
// v1beta1 so a cluster serving both is collected once, at v1.
var (
	familyAppProjects       = optionalFamily{kuberneteslive.ResourceScopeAppProjects, "argoproj.io", []string{"v1alpha1"}, "appprojects"}
	familyConfigurations    = optionalFamily{kuberneteslive.ResourceScopeCrossplaneConfigurations, "pkg.crossplane.io", []string{"v1"}, "configurations"}
	familyNodePools         = optionalFamily{kuberneteslive.ResourceScopeNodePools, "karpenter.sh", []string{"v1", "v1beta1"}, "nodepools"}
	familyEC2NodeClasses    = optionalFamily{kuberneteslive.ResourceScopeEC2NodeClasses, "karpenter.k8s.aws", []string{"v1", "v1beta1"}, "ec2nodeclasses"}
	familyGrafanaDashboards = optionalFamily{kuberneteslive.ResourceScopeGrafanaDashboards, "grafana.integreatly.org", []string{"v1beta1"}, "grafanadashboards"}
	familyGrafanaFolders    = optionalFamily{kuberneteslive.ResourceScopeGrafanaFolders, "grafana.integreatly.org", []string{"v1beta1"}, "grafanafolders"}
)

// platformStatic is one static platform family: the controller family it
// belongs to, and the mapper that fills the object's typed summary.
type platformStatic struct {
	family   optionalFamily
	platform string
	fill     func(object *kuberneteslive.PlatformResourceObject, obj map[string]any)
}

func platformStatics() []platformStatic {
	return []platformStatic{
		{familyAppProjects, kuberneteslive.PlatformFamilyArgoCD, fillAppProject},
		{familyConfigurations, kuberneteslive.PlatformFamilyCrossplane, fillConfiguration},
		{familyNodePools, kuberneteslive.PlatformFamilyKarpenter, fillNodePool},
		{familyEC2NodeClasses, kuberneteslive.PlatformFamilyKarpenter, fillEC2NodeClass},
		{familyGrafanaDashboards, kuberneteslive.PlatformFamilyGrafana, fillGrafanaDashboard},
		{familyGrafanaFolders, kuberneteslive.PlatformFamilyGrafana, fillGrafanaFolder},
	}
}

// collectPlatformResources collects the static platform families, then the
// discovered Crossplane ProviderConfigs, then the XRD-declared Claims and
// composite resources.
func (r *optionalRun) collectPlatformResources(ctx context.Context) error {
	for _, static := range platformStatics() {
		if r.adapter.platformDisabled(static.platform) {
			continue
		}
		err := r.list(ctx, static.family, func(version string, item *unstructured.Unstructured) {
			object := kuberneteslive.PlatformResourceObject{
				Meta:       unstructuredMeta(static.family.group, version, static.family.resource, item),
				Family:     static.platform,
				Conditions: platformConditions(item.Object),
			}
			static.fill(&object, item.Object)
			r.out.PlatformResources = append(r.out.PlatformResources, object)
		})
		if err != nil {
			return err
		}
	}
	if r.adapter.platformDisabled(kuberneteslive.PlatformFamilyCrossplane) {
		return nil
	}
	if err := r.collectProviderConfigs(ctx); err != nil {
		return err
	}
	return r.collectCrossplaneComposites(ctx)
}
