// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"bytes"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// rbacDoc is the slice of a Kubernetes manifest the RBAC guard reads.
type rbacDoc struct {
	Kind  string `yaml:"kind"`
	Rules []struct {
		APIGroups       []string `yaml:"apiGroups"`
		Resources       []string `yaml:"resources"`
		NonResourceURLs []string `yaml:"nonResourceURLs"`
		Verbs           []string `yaml:"verbs"`
	} `yaml:"rules"`
}

// loadRBACRules returns the ClusterRole rules of one deploy manifest as
// group/resource -> verbs, plus the verbs granted on non-resource URLs.
func loadRBACRules(t *testing.T, path string) (map[string][]string, [][]string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	granted := map[string][]string{}
	var nonResource [][]string
	decoder := yaml.NewDecoder(bytes.NewReader(raw))
	for {
		var doc rbacDoc
		if err := decoder.Decode(&doc); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatalf("decode %s: %v", path, err)
		}
		if doc.Kind != "ClusterRole" {
			continue
		}
		for _, rule := range doc.Rules {
			if len(rule.NonResourceURLs) > 0 {
				nonResource = append(nonResource, rule.Verbs)
				continue
			}
			for _, group := range rule.APIGroups {
				for _, resource := range rule.Resources {
					key := group + "/" + resource
					granted[key] = append(granted[key], rule.Verbs...)
				}
			}
		}
	}
	return granted, nonResource
}

// TestReadOnlyRBACManifestCoversEveryListedResource checks
// deploy/rbac-readonly.yaml against the resources the adapter lists: every
// one is granted `list`, nothing is granted beyond `list`, and Secrets are
// never named. Only the optional-family rules are derived from the adapter's
// family constants. The core group/resource pairs are a curated snapshot, so
// adding or removing a core list call in adapter.go, core_objects.go,
// identity.go, network.go, or workloads.go also means editing that snapshot
// here and the manifest; the test does not discover them.
func TestReadOnlyRBACManifestCoversEveryListedResource(t *testing.T) {
	t.Parallel()

	granted, nonResource := loadRBACRules(t, "../../deploy/rbac-readonly.yaml")

	// Curated snapshot of the core group/resource pairs the adapter lists
	// (adapter.go, core_objects.go, identity.go, network.go, workloads.go).
	// Update it by hand alongside those files. The optional families below
	// come from the adapter's constants and need no manual edit.
	want := []string{
		"/namespaces", "/pods", "/services", "/serviceaccounts", "/nodes",
		"/persistentvolumes", "/persistentvolumeclaims", "/configmaps",
		"apps/deployments", "apps/replicasets", "apps/statefulsets", "apps/daemonsets",
		"batch/jobs", "batch/cronjobs",
		"networking.k8s.io/ingresses", "networking.k8s.io/networkpolicies",
		"autoscaling/horizontalpodautoscalers", "policy/poddisruptionbudgets",
		"rbac.authorization.k8s.io/roles", "rbac.authorization.k8s.io/clusterroles",
		"rbac.authorization.k8s.io/rolebindings", "rbac.authorization.k8s.io/clusterrolebindings",
	}
	for _, family := range []optionalFamily{
		familyExternalSecrets, familySecretProviderClasses, familyGateways,
		familyHTTPRoutes, familyGRPCRoutes, familyArgoApplications,
		familyArgoApplicationSets, familyFluxKustomizations, familyFluxHelmReleases,
		familySecretStores, familyClusterSecretStores, familyAppProjects,
		familyConfigurations, familyXRDs, familyNodePools, familyEC2NodeClasses,
		familyGrafanaDashboards, familyGrafanaFolders,
	} {
		want = append(want, family.group+"/"+family.resource)
	}
	for _, key := range want {
		if verbs := granted[key]; len(verbs) != 1 || verbs[0] != "list" {
			t.Errorf("%s verbs = %v, want exactly [list]", key, verbs)
		}
	}
	if len(granted) != len(want) {
		t.Errorf("manifest grants %d group/resource pairs, adapter lists %d", len(granted), len(want))
	}
	for key, verbs := range granted {
		for _, verb := range verbs {
			if verb != "list" {
				t.Errorf("%s grants %q; only list is allowed", key, verb)
			}
		}
	}
	for key := range granted {
		if strings.HasSuffix(key, "/secrets") {
			t.Errorf("%s is granted; the collector never reads Secrets", key)
		}
	}
	if len(nonResource) != 1 || len(nonResource[0]) != 1 || nonResource[0][0] != "get" {
		t.Errorf("non-resource rules = %v, want one get-only discovery rule", nonResource)
	}
}

// TestCrossplaneDynamicRBACManifestIsListOnly guards the optional Crossplane
// grant: ProviderConfigs only, list only, never Secrets.
func TestCrossplaneDynamicRBACManifestIsListOnly(t *testing.T) {
	t.Parallel()

	granted, _ := loadRBACRules(t, "../../deploy/rbac-crossplane-dynamic.yaml")
	if verbs := granted["*/providerconfigs"]; len(verbs) != 1 || verbs[0] != "list" {
		t.Errorf("*/providerconfigs verbs = %v, want exactly [list]", verbs)
	}
	for key, verbs := range granted {
		for _, verb := range verbs {
			if verb != "list" {
				t.Errorf("%s grants %q; only list is allowed", key, verb)
			}
		}
	}
	for key := range granted {
		if strings.HasSuffix(key, "/secrets") {
			t.Errorf("%s must never be granted", key)
		}
	}
}
