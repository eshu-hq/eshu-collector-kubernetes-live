// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"strings"

	"k8s.io/apimachinery/pkg/runtime"
)

// SecretStore and ClusterSecretStore fixtures for provider resolution
// (eshu-hq/eshu-collector-kubernetes-live#45). Every value nested under
// spec.provider carries the canary: the collector may read only the
// top-level provider key name.

// canaryLowerKey is the canary as a lowercased provider key: the shape check
// must reject it, and no fact, result, or log may carry it.
var canaryLowerKey = strings.ToLower(canary)

// canaryAWSProvider is a spec.provider block with one "aws" key whose every
// nested field (region, role ARN, auth secret refs, JWT service account,
// session tags) carries the canary.
func canaryAWSProvider() map[string]any {
	return map[string]any{"aws": map[string]any{
		"service": "SecretsManager",
		"region":  canary,
		"role":    "arn:aws:iam::000000000000:role/" + canary,
		"auth": map[string]any{
			"secretRef": map[string]any{
				"accessKeyIDSecretRef":     map[string]any{"name": canary, "key": canary},
				"secretAccessKeySecretRef": map[string]any{"name": canary, "key": canary},
			},
			"jwt": map[string]any{"serviceAccountRef": map[string]any{"name": canary}},
		},
		"sessionTags": []any{map[string]any{"key": canary, "value": canary}},
	}}
}

// canaryVaultProvider is a spec.provider block with one "vault" key whose
// server, CA bundle, and token auth carry the canary.
func canaryVaultProvider() map[string]any {
	return map[string]any{"vault": map[string]any{
		"server":   "https://" + canary + ".example.test",
		"caBundle": canary,
		"auth":     map[string]any{"tokenSecretRef": map[string]any{"name": canary, "key": canary}},
	}}
}

// storeRef builds an ExternalSecret secretStoreRef; an empty kind is omitted
// so the SecretStore default applies.
func storeRef(name, kind string) map[string]any {
	ref := map[string]any{"name": name}
	if kind != "" {
		ref["kind"] = kind
	}
	return ref
}

// storeExternalSecret builds one v1 ExternalSecret in namespace with the
// given top-level store ref, extra spec fields merged in.
func storeExternalSecret(namespace, name string, ref map[string]any, extra map[string]any) runtime.Object {
	spec := map[string]any{
		"secretStoreRef": ref,
		"data": []any{map[string]any{
			"secretKey": "VALUE",
			"remoteRef": map[string]any{"key": "/app/" + name},
		}},
	}
	for key, value := range extra {
		spec[key] = value
	}
	return crd("external-secrets.io/v1", "ExternalSecret", namespace, name, map[string]any{"spec": spec})
}

// secretStore builds one namespaced SecretStore with the given provider
// block; clusterSecretStore builds the cluster-scoped form.
func secretStore(namespace, name string, provider map[string]any) runtime.Object {
	return crd("external-secrets.io/v1", "SecretStore", namespace, name, map[string]any{"spec": map[string]any{"provider": provider}})
}

func clusterSecretStore(name string, provider map[string]any) runtime.Object {
	return crd("external-secrets.io/v1", "ClusterSecretStore", "", name, map[string]any{"spec": map[string]any{"provider": provider}})
}

// storeResolutionCRDs seeds every resolution case. wantStoreProviders is the
// provider each ExternalSecret must resolve to ("" means fail closed).
func storeResolutionCRDs() []runtime.Object {
	return []runtime.Object{
		secretStore("shop", "aws-store", canaryAWSProvider()),
		secretStore("shop", "vault-store", canaryVaultProvider()),
		secretStore("shop", "two-keys", map[string]any{"aws": map[string]any{"region": canary}, "vault": map[string]any{"server": canary}}),
		secretStore("shop", "no-keys", map[string]any{}),
		secretStore("shop", "bad-key", map[string]any{canary: map[string]any{"token": canary}}),
		secretStore("shop", "shared", canaryVaultProvider()),
		clusterSecretStore("aws-sm", canaryAWSProvider()),
		clusterSecretStore("shared", canaryAWSProvider()),

		storeExternalSecret("shop", "orders-db", storeRef("aws-store", ""), nil),
		storeExternalSecret("shop", "explicit-kind", storeRef("aws-store", "SecretStore"), nil),
		storeExternalSecret("shop", "cluster-db", storeRef("aws-sm", "ClusterSecretStore"), nil),
		storeExternalSecret("shop", "vault-app", storeRef("vault-store", ""), nil),
		storeExternalSecret("other", "isolated", storeRef("aws-store", ""), nil),
		storeExternalSecret("shop", "ambiguous", storeRef("two-keys", ""), nil),
		storeExternalSecret("shop", "empty", storeRef("no-keys", ""), nil),
		storeExternalSecret("shop", "bad-key", storeRef("bad-key", ""), nil),
		storeExternalSecret("shop", "missing", storeRef("nope", ""), nil),
		storeExternalSecret("shop", "unknown-kind", storeRef("aws-store", "Bogus"), nil),
		storeExternalSecret("shop", "pick-cluster", storeRef("shared", "ClusterSecretStore"), nil),
		storeExternalSecret("shop", "pick-namespaced", storeRef("shared", ""), nil),
		storeExternalSecret("shop", "same-sourceref", storeRef("aws-store", ""), map[string]any{
			"data": []any{map[string]any{
				"secretKey": "VALUE", "remoteRef": map[string]any{"key": "/app/same"},
				"sourceRef": map[string]any{"storeRef": storeRef("aws-store", "SecretStore")},
			}},
		}),
		storeExternalSecret("shop", "mixed", storeRef("aws-store", ""), map[string]any{
			"data": []any{map[string]any{
				"secretKey": "VALUE", "remoteRef": map[string]any{"key": "/app/mixed"},
				"sourceRef": map[string]any{"storeRef": storeRef("vault-store", "")},
			}},
		}),
		storeExternalSecret("shop", "mixed-cluster", storeRef("aws-store", ""), map[string]any{
			"dataFrom": []any{map[string]any{
				"extract":   map[string]any{"key": "/app/mixed-cluster"},
				"sourceRef": map[string]any{"storeRef": storeRef("aws-sm", "ClusterSecretStore")},
			}},
		}),
		crd("external-secrets.io/v1", "ExternalSecret", "shop", "no-store", map[string]any{"spec": map[string]any{
			"data": []any{map[string]any{"secretKey": "VALUE", "remoteRef": map[string]any{"key": "/app/no-store"}}},
		}}),
		storeExternalSecret("shop", "nameless-ref", map[string]any{"kind": "SecretStore"}, nil),
		storeExternalSecret("shop", "generator", storeRef("aws-store", ""), map[string]any{
			"dataFrom": []any{map[string]any{
				"sourceRef": map[string]any{"generatorRef": map[string]any{"apiVersion": "generators.external-secrets.io/v1alpha1", "kind": "Password", "name": "pw"}},
			}},
		}),
	}
}

// wantStoreProviders is the resolved provider per ExternalSecret name.
var wantStoreProviders = map[string]string{
	"orders-db":       "aws",
	"explicit-kind":   "aws",
	"cluster-db":      "aws",
	"vault-app":       "vault",
	"isolated":        "",
	"ambiguous":       "",
	"empty":           "",
	"bad-key":         "",
	"missing":         "",
	"unknown-kind":    "",
	"pick-cluster":    "aws",
	"pick-namespaced": "vault",
	"same-sourceref":  "aws",
	"mixed":           "",
	"mixed-cluster":   "aws",
	"generator":       "",
	"no-store":        "",
	"nameless-ref":    "",
}

// storeGroupVersions serves ExternalSecrets and both store kinds at v1.
func storeGroupVersions() map[string][]string {
	return map[string][]string{"external-secrets.io/v1": {"externalsecrets", "secretstores", "clustersecretstores"}}
}
