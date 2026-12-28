// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"math"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// Field mappers for the platform families. Each reads a short, fixed list of
// fields and nothing else; a missing or mistyped field is absent, never an
// error, so one malformed CR cannot fail the snapshot.

// maxPlatformConditions bounds the conditions read from one object.
const maxPlatformConditions = 20

// platformConditions maps status.conditions to type, status, and reason. The
// free-text message is never read.
func platformConditions(obj map[string]any) []kuberneteslive.ConditionSummary {
	var out []kuberneteslive.ConditionSummary
	for _, condition := range nestedMaps(obj, "status", "conditions") {
		summary := kuberneteslive.ConditionSummary{
			Type:   nestedString(condition, "type"),
			Status: nestedString(condition, "status"),
			Reason: nestedString(condition, "reason"),
		}
		if summary == (kuberneteslive.ConditionSummary{}) {
			continue
		}
		out = append(out, summary)
		if len(out) == maxPlatformConditions {
			break
		}
	}
	return out
}

// nestedCount returns the length of a list field, or nil when the field is
// missing or not a list. Counts stand in for lists whose elements may carry
// credentials (Argo CD roles and their JWT tokens).
func nestedCount(obj map[string]any, fields ...string) *int32 {
	raw, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if err != nil || !found {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	n := len(list)
	if n > math.MaxInt32 {
		n = math.MaxInt32
	}
	count := int32(n)
	return &count
}

// nestedStringValues reads a string-to-string map, skipping non-string
// values.
func nestedStringValues(obj map[string]any, fields ...string) map[string]string {
	raw := nestedMap(obj, fields...)
	if len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for key, value := range raw {
		if text, ok := value.(string); ok {
			out[key] = text
		}
	}
	return out
}

// sortedMapKeys returns the keys of an object in sorted order.
func sortedMapKeys(obj map[string]any) []string {
	keys := make([]string, 0, len(obj))
	for key := range obj {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// fillAppProject reads source repository patterns and the sizes of
// destinations, roles, and the cluster resource whitelist. The free-text
// description, role names, policies, and JWT tokens are never read.
func fillAppProject(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Kind = "AppProject"
	object.ArgoCD = &kuberneteslive.PlatformArgoCDSummary{
		SourceRepos:                   nestedStrings(obj, "spec", "sourceRepos"),
		DestinationCount:              nestedCount(obj, "spec", "destinations"),
		RoleCount:                     nestedCount(obj, "spec", "roles"),
		ClusterResourceWhitelistCount: nestedCount(obj, "spec", "clusterResourceWhitelist"),
	}
}

// fillConfiguration reads the package reference. Pull secret names, package
// dependencies (which live in package metadata, not on the object), and
// revision history are not read.
func fillConfiguration(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Kind = "Configuration"
	object.Crossplane = &kuberneteslive.PlatformCrossplaneSummary{PackageRef: nestedString(obj, "spec", "package")}
}

// fillProviderConfig reads only the NAME of the credentials Secret. The
// Secret's key, namespace, and every other credentials field stay unread.
func fillProviderConfig(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Kind = "ProviderConfig"
	object.Crossplane = &kuberneteslive.PlatformCrossplaneSummary{
		CredentialSecretName: nestedString(obj, "spec", "credentials", "secretRef", "name"),
	}
}

// fillClaim reads a Claim's bound composite resource and provider config
// names, from the Crossplane v1 and v2 spec paths.
func fillClaim(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Crossplane = &kuberneteslive.PlatformCrossplaneSummary{
		CompositeRefName: firstNonEmpty(nestedString(obj, "spec", "resourceRef", "name"), nestedString(obj, "spec", "crossplane", "resourceRef", "name")),
		ProviderRefName:  nestedString(obj, "spec", "providerConfigRef", "name"),
	}
}

// fillComposite reads a composite resource's bound Claim and provider config
// names, from the Crossplane v1 and v2 spec paths.
func fillComposite(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Crossplane = &kuberneteslive.PlatformCrossplaneSummary{
		ClaimRefName:    firstNonEmpty(nestedString(obj, "spec", "claimRef", "name"), nestedString(obj, "spec", "crossplane", "claimRef", "name")),
		ProviderRefName: nestedString(obj, "spec", "providerConfigRef", "name"),
	}
}

// fillManagedResource reads exactly one leaf of a Crossplane managed
// resource: status.atProvider.arn. The ARN becomes a correlation anchor
// only when it is provably an AWS ARN (aws, aws-cn, or aws-us-gov
// partition); anything else is ignored. spec.forProvider and every other
// status.atProvider field are never read: provider payloads routinely
// carry policy documents and provider-internal identifiers.
func fillManagedResource(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	arn := strings.TrimSpace(nestedString(obj, "status", "atProvider", "arn"))
	for _, prefix := range []string{"arn:aws:", "arn:aws-cn:", "arn:aws-us-gov:"} {
		if strings.HasPrefix(arn, prefix) {
			object.CorrelationAnchors = []string{arn}
			return
		}
	}
}

// fillNodePool reads the node class reference, requirement and limit key
// names (never their values), and the consolidation policy.
func fillNodePool(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Kind = "NodePool"
	var requirementKeys []string
	for _, requirement := range nestedMaps(obj, "spec", "template", "spec", "requirements") {
		requirementKeys = append(requirementKeys, nestedString(requirement, "key"))
	}
	object.Karpenter = &kuberneteslive.PlatformKarpenterSummary{
		NodeClassRef:     nestedString(obj, "spec", "template", "spec", "nodeClassRef", "name"),
		RequirementKeys:  requirementKeys,
		LimitKeys:        sortedMapKeys(nestedMap(obj, "spec", "limits")),
		DisruptionPolicy: nestedString(obj, "spec", "disruption", "consolidationPolicy"),
	}
}

// fillEC2NodeClass reads the node role name and the first AMI selector
// alias. User data, tags, block device mappings, and selector terms other
// than the alias are never read.
func fillEC2NodeClass(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Kind = "EC2NodeClass"
	alias := ""
	for _, term := range nestedMaps(obj, "spec", "amiSelectorTerms") {
		if alias = nestedString(term, "alias"); alias != "" {
			break
		}
	}
	object.Karpenter = &kuberneteslive.PlatformKarpenterSummary{
		AMISelectorAlias: alias,
		RoleName:         nestedString(obj, "spec", "role"),
	}
}

// fillGrafanaDashboard reads the dashboard UID, the folder reference, and
// the Grafana instance selector. spec.json, spec.gzipJson, spec.url,
// spec.configMapRef, spec.datasources, and status.contentCache are never
// read.
func fillGrafanaDashboard(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Kind = "GrafanaDashboard"
	object.Grafana = &kuberneteslive.PlatformGrafanaSummary{
		DashboardUID:           firstNonEmpty(nestedString(obj, "spec", "uid"), nestedString(obj, "status", "uid")),
		FolderRef:              firstNonEmpty(nestedString(obj, "spec", "folderRef"), nestedString(obj, "spec", "folder")),
		InstanceSelectorLabels: nestedStringValues(obj, "spec", "instanceSelector", "matchLabels"),
	}
}

// fillGrafanaFolder reads the parent folder reference and the Grafana
// instance selector. The folder title and permissions are not read.
func fillGrafanaFolder(object *kuberneteslive.PlatformResourceObject, obj map[string]any) {
	object.Kind = "GrafanaFolder"
	object.Grafana = &kuberneteslive.PlatformGrafanaSummary{
		FolderRef:              firstNonEmpty(nestedString(obj, "spec", "parentFolderRef"), nestedString(obj, "spec", "parentFolderUID")),
		InstanceSelectorLabels: nestedStringValues(obj, "spec", "instanceSelector", "matchLabels"),
	}
}
