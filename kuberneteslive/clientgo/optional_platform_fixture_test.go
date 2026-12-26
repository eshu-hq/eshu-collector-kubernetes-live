// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"maps"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Platform controller fixtures (eshu-hq/eshu-collector-kubernetes-live#48):
// one custom resource of every platform family, seeded with the canary in
// every value the collector must not read, plus hostile CompositeResource-
// Definitions the collector must refuse to list.

// Platform group-versions served by the fully populated fixture cluster.
// ec2.aws.upbound.io stands for a Crossplane provider-family API group: it
// serves a managed resource, never a ProviderConfig, so it must never be
// probed for one.
const (
	platformGroup        = "platform.acme.io"
	platformGV           = platformGroup + "/v1alpha1"
	xrdGroupVersion      = "apiextensions.crossplane.io/v1"
	awsProviderGV        = "aws.upbound.io/v1beta1"
	k8sProviderGV        = "kubernetes.crossplane.io/v1alpha1"
	familyProviderGV     = "ec2.aws.upbound.io/v1beta1"
	hostileEvilGroup     = "evil.acme.io"
	hostileRBACGroup     = "rbac.authorization.k8s.io"
	platformCRDGroupSkip = "providerconfigusages"
)

// platformGroupVersions are the group-versions and resources the fixture
// cluster serves for the platform families, merged into the optional ones.
func platformGroupVersions() map[string][]string {
	return map[string][]string{
		"pkg.crossplane.io/v1":            {"configurations", "providers"},
		awsProviderGV:                     {"providerconfigs", platformCRDGroupSkip},
		k8sProviderGV:                     {"providerconfigs"},
		familyProviderGV:                  {"instances"},
		xrdGroupVersion:                   {"compositeresourcedefinitions", "compositions"},
		platformGV:                        {"xdatabases", "databases"},
		hostileEvilGroup + "/v1":          {"secrets", "widgets"},
		hostileRBACGroup + "/v1":          {"clusterroles"},
		"karpenter.sh/v1":                 {"nodepools"},
		"karpenter.sh/v1beta1":            {"nodepools"},
		"karpenter.k8s.aws/v1":            {"ec2nodeclasses"},
		"grafana.integreatly.org/v1beta1": {"grafanadashboards", "grafanafolders", "grafanas"},
	}
}

// platformGVRs registers every platform resource the fixture lists with the
// fake dynamic client. The hostile resources are deliberately absent: listing
// one panics the fake, which fails the test.
var platformGVRs = map[schema.GroupVersionResource]string{
	{Group: "argoproj.io", Version: "v1alpha1", Resource: "appprojects"}:                            "AppProjectList",
	{Group: "pkg.crossplane.io", Version: "v1", Resource: "configurations"}:                         "ConfigurationList",
	{Group: "aws.upbound.io", Version: "v1beta1", Resource: "providerconfigs"}:                      "ProviderConfigList",
	{Group: "kubernetes.crossplane.io", Version: "v1alpha1", Resource: "providerconfigs"}:           "ProviderConfigList",
	{Group: "apiextensions.crossplane.io", Version: "v1", Resource: "compositeresourcedefinitions"}: "CompositeResourceDefinitionList",
	{Group: platformGroup, Version: "v1alpha1", Resource: "xdatabases"}:                             "XDatabaseList",
	{Group: platformGroup, Version: "v1alpha1", Resource: "databases"}:                              "DatabaseList",
	{Group: "karpenter.sh", Version: "v1", Resource: "nodepools"}:                                   "NodePoolList",
	{Group: "karpenter.sh", Version: "v1beta1", Resource: "nodepools"}:                              "NodePoolList",
	{Group: "karpenter.k8s.aws", Version: "v1", Resource: "ec2nodeclasses"}:                         "EC2NodeClassList",
	{Group: "grafana.integreatly.org", Version: "v1beta1", Resource: "grafanadashboards"}:           "GrafanaDashboardList",
	{Group: "grafana.integreatly.org", Version: "v1beta1", Resource: "grafanafolders"}:              "GrafanaFolderList",
}

func init() {
	maps.Copy(optionalGVRs, platformGVRs)
}

// condition builds one status condition carrying the canary as its message.
func platformCondition(conditionType, status, reason string) map[string]any {
	return map[string]any{"type": conditionType, "status": status, "reason": reason, "message": canary}
}

// xrd builds one CompositeResourceDefinition. claimKind and claimPlural may
// be empty for an XRD that offers no Claim.
func xrd(name, group, kind, plural, claimKind, claimPlural string) runtime.Object {
	spec := map[string]any{
		"group": group,
		"names": map[string]any{"kind": kind, "plural": plural},
		"versions": []any{
			map[string]any{"name": "v1alpha0", "served": false, "referenceable": false},
			map[string]any{"name": "v1alpha1", "served": true, "referenceable": true},
		},
	}
	if claimKind != "" {
		spec["claimNames"] = map[string]any{"kind": claimKind, "plural": claimPlural}
	}
	return crd("apiextensions.crossplane.io/v1", "CompositeResourceDefinition", "", name, map[string]any{
		"spec":   spec,
		"status": map[string]any{"conditions": []any{platformCondition("Established", "True", "WatchingCompositeResource")}},
	})
}

// platformCRDs returns the platform custom resources of the fixture cluster.
func platformCRDs() []runtime.Object {
	return []runtime.Object{
		crd("argoproj.io/v1alpha1", "AppProject", "argocd", "payments", map[string]any{
			"spec": map[string]any{
				"description": "Payments project, deploy token " + canaryToken,
				"sourceRepos": []any{
					"https://bot:" + canaryToken + "@github.com/org/repo.git?private_token=" + canaryQuery,
					"https://github.com/org/*", "*",
				},
				"destinations": []any{
					map[string]any{"server": "https://kubernetes.default.svc", "namespace": "shop"},
					map[string]any{"server": "https://admin:" + canary + "@other.example.test", "namespace": "*"},
				},
				"roles": []any{map[string]any{
					"name": "ci", "policies": []any{"p, proj:payments:ci, applications, sync, payments/*, " + canary},
					"jwtTokens": []any{map[string]any{"iat": int64(1), "id": canary}},
				}},
				"clusterResourceWhitelist": []any{map[string]any{"group": "*", "kind": "*"}},
			},
			"status": map[string]any{
				"jwtTokensByRole": map[string]any{"ci": map[string]any{"items": []any{map[string]any{"id": canary}}}},
				"conditions":      []any{platformCondition("Ready", "True", "Synced")},
			},
		}),
		crd("pkg.crossplane.io/v1", "Configuration", "", "platform", map[string]any{
			"spec": map[string]any{
				"package":            "xpkg.upbound.io/acme/platform@sha256:" + "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
				"packagePullSecrets": []any{map[string]any{"name": canary}},
			},
			"status": map[string]any{"conditions": []any{platformCondition("Healthy", "True", "HealthyPackageRevision")}},
		}),
		crd("pkg.crossplane.io/v1", "Configuration", "", "mirror", map[string]any{
			"spec": map[string]any{"package": "https://bot:" + canaryToken + "@registry.example.test/acme/mirror:v1?token=" + canaryQuery},
		}),
		crd("aws.upbound.io/v1beta1", "ProviderConfig", "", "default", map[string]any{
			"spec": map[string]any{
				"credentials": map[string]any{
					"source":    "Secret",
					"secretRef": map[string]any{"name": "aws-creds", "namespace": "crossplane-system", "key": canary},
				},
				"assumeRoleChain": []any{map[string]any{"roleARN": "arn:aws:iam::000000000000:role/" + canary}},
			},
			"status": map[string]any{"conditions": []any{platformCondition("Ready", "True", "Available")}},
		}),
		crd("kubernetes.crossplane.io/v1alpha1", "ProviderConfig", "", "k8s", map[string]any{
			"spec": map[string]any{"credentials": map[string]any{"source": "Secret", "secretRef": map[string]any{"name": "k8s-creds", "namespace": "crossplane-system", "key": canary}}},
		}),
		xrd("xdatabases.platform.acme.io", platformGroup, "XDatabase", "xdatabases", "Database", "databases"),
		// Hostile XRDs: each must be refused before any list is issued.
		xrd("clusterroles.rbac.authorization.k8s.io", hostileRBACGroup, "ClusterRole", "clusterroles", "", ""),
		xrd("secrets.evil.acme.io", hostileEvilGroup, "Secret", "secrets", "", ""),
		xrd("widgets.evil.acme.io", hostileEvilGroup, "not a kind", "widgets", "", ""),
		crd(platformGV, "Database", "shop", "orders-db", map[string]any{
			"spec": map[string]any{
				"resourceRef":                map[string]any{"name": "orders-db-x7k2p"},
				"providerConfigRef":          map[string]any{"name": "default"},
				"parameters":                 map[string]any{"password": canary},
				"writeConnectionSecretToRef": map[string]any{"name": canary},
			},
			"status": map[string]any{"conditions": []any{platformCondition("Ready", "True", "Available")}},
		}),
		crd(platformGV, "XDatabase", "", "orders-db-x7k2p", map[string]any{
			"spec": map[string]any{
				"claimRef":   map[string]any{"name": "orders-db", "namespace": "shop"},
				"parameters": map[string]any{"password": canary},
			},
			"status": map[string]any{"conditions": []any{platformCondition("Synced", "True", "ReconcileSuccess")}},
		}),
		crd("karpenter.sh/v1", "NodePool", "", "general", map[string]any{
			"spec": map[string]any{
				"template": map[string]any{"spec": map[string]any{
					"nodeClassRef": map[string]any{"group": "karpenter.k8s.aws", "kind": "EC2NodeClass", "name": "default"},
					"requirements": []any{
						map[string]any{"key": "karpenter.sh/capacity-type", "operator": "In", "values": []any{canary}},
						map[string]any{"key": "topology.kubernetes.io/zone", "operator": "In", "values": []any{"us-east-1a"}},
					},
				}},
				"limits":     map[string]any{"cpu": "1000", "memory": "1000Gi"},
				"disruption": map[string]any{"consolidationPolicy": "WhenEmptyOrUnderutilized"},
			},
			"status": map[string]any{"conditions": []any{platformCondition("Ready", "True", "Ready")}},
		}),
		// A v1beta1 copy: v1 is preferred, so this one is never listed.
		crd("karpenter.sh/v1beta1", "NodePool", "", "legacy", map[string]any{"spec": map[string]any{}}),
		crd("karpenter.k8s.aws/v1", "EC2NodeClass", "", "default", map[string]any{
			"spec": map[string]any{
				"role":             "KarpenterNodeRole",
				"amiSelectorTerms": []any{map[string]any{"alias": "al2023@latest"}},
				"userData":         "#!/bin/bash\nexport TOKEN=" + canary,
				"tags":             map[string]any{"secret": canary},
			},
		}),
		crd("grafana.integreatly.org/v1beta1", "GrafanaDashboard", "monitoring", "latency", map[string]any{
			"spec": map[string]any{
				"json":             `{"title":"` + canary + `","panels":[]}`,
				"folderRef":        "platform",
				"uid":              "latency-uid",
				"instanceSelector": map[string]any{"matchLabels": map[string]any{"dashboards": "grafana", "api_token": canary}},
				"datasources":      []any{map[string]any{"inputName": "DS", "datasourceName": canary}},
			},
			"status": map[string]any{"contentCache": canary, "conditions": []any{platformCondition("DashboardSynchronized", "True", "ApplySuccessful")}},
		}),
		crd("grafana.integreatly.org/v1beta1", "GrafanaFolder", "monitoring", "platform", map[string]any{
			"spec": map[string]any{
				"title":            canary,
				"permissions":      canary,
				"instanceSelector": map[string]any{"matchLabels": map[string]any{"dashboards": "grafana"}},
			},
		}),
	}
}
