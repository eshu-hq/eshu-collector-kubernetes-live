// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"maps"
	"slices"
	"strconv"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

// Shared optional-CRD test fixture: discovery resource lists, a fake dynamic
// client that knows every optional list kind, and canary-seeded custom
// resources.

// Canary URL components the Git URL sanitizer must strip.
const (
	canaryToken = "CANARY_TOKEN"
	canaryQuery = "CANARY_QUERY"
)

// optionalGVRs maps every optional group-version-resource to its list kind.
var optionalGVRs = map[schema.GroupVersionResource]string{
	{Group: "external-secrets.io", Version: "v1", Resource: "externalsecrets"}:              "ExternalSecretList",
	{Group: "external-secrets.io", Version: "v1beta1", Resource: "externalsecrets"}:         "ExternalSecretList",
	{Group: "external-secrets.io", Version: "v1", Resource: "secretstores"}:                 "SecretStoreList",
	{Group: "external-secrets.io", Version: "v1beta1", Resource: "secretstores"}:            "SecretStoreList",
	{Group: "external-secrets.io", Version: "v1", Resource: "clustersecretstores"}:          "ClusterSecretStoreList",
	{Group: "external-secrets.io", Version: "v1beta1", Resource: "clustersecretstores"}:     "ClusterSecretStoreList",
	{Group: "secrets-store.csi.x-k8s.io", Version: "v1", Resource: "secretproviderclasses"}: "SecretProviderClassList",
	{Group: gatewayAPIGroup, Version: "v1", Resource: "gateways"}:                           "GatewayList",
	{Group: gatewayAPIGroup, Version: "v1", Resource: "httproutes"}:                         "HTTPRouteList",
	{Group: gatewayAPIGroup, Version: "v1", Resource: "grpcroutes"}:                         "GRPCRouteList",
	{Group: "argoproj.io", Version: "v1alpha1", Resource: "applications"}:                   "ApplicationList",
	{Group: "argoproj.io", Version: "v1alpha1", Resource: "applicationsets"}:                "ApplicationSetList",
	{Group: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations"}:       "KustomizationList",
	{Group: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases"}:              "HelmReleaseList",
}

// newOptionalDynamic returns a fake dynamic client seeded with objects. Each
// object is stored under its explicit optionalGVRs resource: seeding through
// the constructor would let the tracker guess the resource from the kind
// (meta.UnsafeGuessKindToResource turns Gateway into "gatewaies"), so a
// Gateway list would silently come back empty.
func newOptionalDynamic(objects ...runtime.Object) *dynamicfake.FakeDynamicClient {
	client := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), optionalGVRs)
	for _, object := range objects {
		u, ok := object.(*unstructured.Unstructured)
		if !ok {
			panic("optional fixture objects must be *unstructured.Unstructured")
		}
		if err := client.Tracker().Create(optionalGVR(u), u, u.GetNamespace()); err != nil {
			panic("seed optional fixture: " + err.Error())
		}
	}
	return client
}

// optionalGVR returns the optionalGVRs resource serving u's apiVersion and
// kind.
func optionalGVR(u *unstructured.Unstructured) schema.GroupVersionResource {
	gvk := u.GroupVersionKind()
	for gvr, listKind := range optionalGVRs {
		if gvr.Group == gvk.Group && gvr.Version == gvk.Version && listKind == gvk.Kind+"List" {
			return gvr
		}
	}
	panic("no optional resource for " + gvk.String())
}

// serveGroupVersions makes the fake clientset's discovery report resources
// (by "group/version" key) as served.
func serveGroupVersions(t *testing.T, client *fake.Clientset, served map[string][]string) {
	t.Helper()
	discovery, ok := client.Discovery().(*fakediscovery.FakeDiscovery)
	if !ok {
		t.Fatalf("discovery is %T, want *fake.FakeDiscovery", client.Discovery())
	}
	for gv, resources := range served {
		list := &metav1.APIResourceList{GroupVersion: gv}
		for _, resource := range resources {
			list.APIResources = append(list.APIResources, metav1.APIResource{Name: resource, Namespaced: true})
		}
		discovery.Resources = append(discovery.Resources, list)
	}
}

// allOptionalGroupVersions serves every optional family, with External
// Secrets at both v1 and v1beta1.
func allOptionalGroupVersions() map[string][]string {
	out := map[string][]string{
		"external-secrets.io/v1":         {"externalsecrets", "secretstores", "clustersecretstores"},
		"external-secrets.io/v1beta1":    {"externalsecrets"},
		"secrets-store.csi.x-k8s.io/v1":  {"secretproviderclasses"},
		gatewayAPIGroup + "/v1":          {"gateways", "httproutes", "grpcroutes"},
		"argoproj.io/v1alpha1":           {"applications", "applicationsets", "appprojects"},
		"kustomize.toolkit.fluxcd.io/v1": {"kustomizations"},
		"helm.toolkit.fluxcd.io/v2":      {"helmreleases"},
	}
	maps.Copy(out, platformGroupVersions())
	return out
}

// crd builds one unstructured custom resource seeded with canary-bearing
// metadata: non-allowlisted annotations, a sensitive-shaped label, and
// value-bound SDK safe keys with values the validator would reject.
func crd(apiVersion, kind, namespace, name string, fields map[string]any) *unstructured.Unstructured {
	object := map[string]any{
		"apiVersion": apiVersion,
		"kind":       kind,
		"metadata": map[string]any{
			"namespace": namespace,
			"name":      name,
			"uid":       "uid-" + kind + "-" + name,
			"labels": map[string]any{
				"app":                           name,
				"secrets-store.csi.k8s.io/used": "true",
				"http_tokens":                   "sometimes",
				"env_from_secret":               "yes",
			},
			"annotations": map[string]any{
				"kubectl.kubernetes.io/last-applied-configuration": `{"data":{"p":"` + canary + `"}}`,
				"example.com/unlisted":                             canary,
			},
		},
	}
	for key, value := range fields {
		object[key] = value
	}
	return &unstructured.Unstructured{Object: object}
}

// canaryCRDs returns one object per optional family (and a v1beta1 copy of
// the ExternalSecret) with the canary in every value the collector must not
// read: templates, Helm values, condition messages, header filters, and Git
// URL credentials.
func canaryCRDs() []runtime.Object {
	return []runtime.Object{
		crd("external-secrets.io/v1", "ExternalSecret", "shop", "checkout-db", map[string]any{
			"spec": map[string]any{
				"refreshInterval": "1h",
				"secretStoreRef":  map[string]any{"name": "aws-sm", "kind": "ClusterSecretStore"},
				"target":          map[string]any{"template": map[string]any{"data": map[string]any{"p": canary}}},
				"data": []any{map[string]any{
					"secretKey": "DB_PASSWORD",
					"remoteRef": map[string]any{"key": "prod/checkout/db", "property": "password", "version": "AWSCURRENT"},
				}},
				"dataFrom": []any{
					map[string]any{"extract": map[string]any{"key": "prod/checkout/extra"}},
					map[string]any{"find": map[string]any{"name": map[string]any{"regexp": canary}}},
				},
			},
			"status": map[string]any{"conditions": []any{map[string]any{"type": "Ready", "status": "True", "reason": "SecretSynced", "message": canary}}},
		}),
		// The ClusterSecretStore checkout-db names: only the top-level
		// provider key ("aws") may be read; every nested value is a canary.
		crd("external-secrets.io/v1", "ClusterSecretStore", "", "aws-sm", map[string]any{
			"spec": map[string]any{"provider": canaryAWSProvider()},
		}),
		crd("external-secrets.io/v1beta1", "ExternalSecret", "shop", "checkout-db", map[string]any{
			"spec": map[string]any{"secretStoreRef": map[string]any{"name": "aws-sm"}},
		}),
		crd("secrets-store.csi.x-k8s.io/v1", "SecretProviderClass", "shop", "tls-certs", map[string]any{
			"spec": map[string]any{
				"provider": "aws",
				"parameters": map[string]any{
					"objects":         "- objectName: \"arn:aws:secretsmanager:us-east-1:000000000000:secret:tls\"\n  objectAlias: tls\n  objectVersion: v1\n",
					"pathTranslation": canary,
				},
				"secretObjects": []any{map[string]any{
					"secretName": "spc-tls", "type": "kubernetes.io/tls",
					"data": []any{map[string]any{"objectName": "tls", "key": "tls.crt"}},
				}},
			},
		}),
		crd(gatewayAPIGroup+"/v1", "Gateway", "infra", "public", map[string]any{
			"spec": map[string]any{
				"gatewayClassName": "istio",
				"listeners": []any{map[string]any{
					"name": "https", "protocol": "HTTPS", "port": int64(443),
					"tls": map[string]any{"certificateRefs": []any{map[string]any{"name": "public-tls"}}},
				}},
			},
			"status": map[string]any{"addresses": []any{map[string]any{"type": "IPAddress", "value": "10.0.0.5"}}},
		}),
		crd(gatewayAPIGroup+"/v1", "HTTPRoute", "shop", "checkout", map[string]any{
			"spec": map[string]any{
				"hostnames": []any{"shop.example.test"},
				"parentRefs": []any{
					map[string]any{"name": "public", "namespace": "infra", "sectionName": "https"},
					map[string]any{"name": "checkout", "kind": "Service", "group": ""},
				},
				"rules": []any{map[string]any{
					"matches":     []any{map[string]any{"path": map[string]any{"type": "PathPrefix", "value": "/checkout"}}},
					"filters":     []any{map[string]any{"type": "RequestHeaderModifier", "requestHeaderModifier": map[string]any{"set": []any{map[string]any{"name": "Authorization", "value": canary}}}}},
					"backendRefs": []any{map[string]any{"name": "checkout", "port": int64(8080), "weight": int64(90)}},
				}},
			},
		}),
		crd(gatewayAPIGroup+"/v1", "GRPCRoute", "shop", "rpc", map[string]any{
			"spec": map[string]any{
				"parentRefs": []any{map[string]any{"name": "public", "namespace": "infra"}},
				"rules":      []any{map[string]any{"backendRefs": []any{map[string]any{"name": "rpc", "port": int64(9090)}}}},
			},
		}),
		crd("argoproj.io/v1alpha1", "Application", "argocd", "checkout", map[string]any{
			"spec": map[string]any{
				"project": "default",
				"source": map[string]any{
					"repoURL":        "https://bot:" + canaryToken + "@github.com/org/repo.git?private_token=" + canaryQuery,
					"path":           "deploy/checkout",
					"targetRevision": "main",
					"helm":           map[string]any{"values": "password: " + canary},
				},
				"destination": map[string]any{"server": "https://kubernetes.default.svc", "namespace": "shop"},
			},
			"status": map[string]any{
				"sync":   map[string]any{"status": "Synced", "revision": "0123abc"},
				"health": map[string]any{"status": "Healthy", "message": canary},
			},
		}),
		crd("argoproj.io/v1alpha1", "ApplicationSet", "argocd", "fleet", map[string]any{
			"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
				"project": "fleet",
				"source":  map[string]any{"repoURL": "ssh://deploy:" + canaryToken + "@git.example.test/org/fleet.git", "path": "{{path}}"},
			}}},
		}),
		crd("kustomize.toolkit.fluxcd.io/v1", "Kustomization", "flux-system", "apps", map[string]any{
			"spec": map[string]any{
				"path": "./apps", "targetNamespace": "shop",
				"kubeConfig": map[string]any{"secretRef": map[string]any{"name": canary}},
			},
			"status": map[string]any{
				"lastAppliedRevision": "main@sha1:abc",
				"conditions":          []any{map[string]any{"type": "Ready", "status": "True", "reason": "ReconciliationSucceeded", "message": canary}},
			},
		}),
		crd("helm.toolkit.fluxcd.io/v2", "HelmRelease", "flux-system", "redis", map[string]any{
			"spec": map[string]any{
				"chart":  map[string]any{"spec": map[string]any{"chart": "oci://bot:" + canaryToken + "@ghcr.io/org/charts/redis?token=" + canaryQuery, "version": "18.x"}},
				"values": map[string]any{"password": canary},
			},
			"status": map[string]any{"lastAttemptedRevision": "18.1.0"},
		}),
	}
}

// bypassRepoURLs are credential-bearing repoURL shapes that once slipped
// past redact.RepoURL; canaryCRDs seeds one Argo CD Application per shape.
var bypassRepoURLs = []string{
	"https:/bot:" + canaryToken + "@github.com/org/repo.git",
	"bot:abc/" + canaryToken + "@github.com:org/repo.git",
	canaryToken + "@github.com/org/repo.git",
	"https://user:a/" + canaryToken + "@host/repo",
	"https://bot:12345/" + canaryToken + "%40github.com/org/repo.git",
	"https://github.com/org/repo.git;jsessionid=" + canaryToken,
	"https://" + canaryToken + "?x@github.com/org/repo.git",
	"https://" + canaryToken + "?x%40github.com/org/repo.git",
	"https://" + canaryToken + "#x@github.com/org/repo.git",
	"https://" + canaryToken + "#x%40github.com/org/repo.git",
	"https://bot:12345/" + canaryToken + ";x@github.com/org/repo.git",
	"https://bot:12345/" + canaryToken + ";x%40github.com/org/repo.git",
	"https:/bot:" + canaryToken + "?x@github.com/org/repo.git",
	"https:/bot:" + canaryToken + "?x%40github.com/org/repo.git",
	canaryToken + "?x@github.com/org/repo.git",
	canaryToken + "?x%40github.com/org/repo.git",
	canaryToken + ";x@github.com/org/repo.git",
	canaryToken + ";x%40github.com/org/repo.git",
	"bot:abc/" + canaryToken + "?x@github.com:org/repo.git",
	"bot:abc/" + canaryToken + "?x%40github.com:org/repo.git",
	"git@bot:" + canaryToken + "/x;y@github.com:org/repo.git",
	"git@bot:" + canaryToken + "/x;y%40github.com:org/repo.git",
}

// bypassCharts are credential-bearing Flux HelmRelease chart shapes that
// once skipped redact.RepoURL because they carried no "://" or literal "@".
var bypassCharts = []string{
	canaryToken + "%40ghcr.io/org/charts/redis",
	"https:/bot:" + canaryToken + "%40ghcr.io/org/charts/redis",
	"ghcr.io/org/charts/redis?token=" + canaryToken,
	"ghcr.io/org/charts/redis;jsessionid=" + canaryToken,
}

// bypassApplications returns one Argo CD Application per bypassRepoURLs
// entry and one Flux HelmRelease per bypassCharts entry.
func bypassApplications() []runtime.Object {
	out := make([]runtime.Object, 0, len(bypassRepoURLs)+len(bypassCharts))
	for i, repoURL := range bypassRepoURLs {
		out = append(out, crd("argoproj.io/v1alpha1", "Application", "argocd", "bypass-"+strconv.Itoa(i), map[string]any{
			"spec": map[string]any{"source": map[string]any{"repoURL": repoURL, "path": "deploy"}},
		}))
	}
	for i, chart := range bypassCharts {
		out = append(out, crd("helm.toolkit.fluxcd.io/v2", "HelmRelease", "flux-system", "bypass-chart-"+strconv.Itoa(i), map[string]any{
			"spec": map[string]any{"chart": map[string]any{"spec": map[string]any{"chart": chart}}},
		}))
	}
	return out
}

// canaryAdapter builds the adapter over client with every optional family
// served and seeded with canaryCRDs.
func canaryAdapter(t *testing.T, client *fake.Clientset) (*Adapter, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	serveGroupVersions(t, client, allOptionalGroupVersions())
	dynamicClient := newOptionalDynamic(slices.Concat(canaryCRDs(), bypassApplications(), platformCRDs())...)
	return NewAdapter(client, WithDynamicClient(dynamicClient)), dynamicClient
}
