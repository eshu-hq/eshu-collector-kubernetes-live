// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"errors"
	"fmt"
	"strings"
)

// Platform resource acceptance rules.
//
// Provenance: these rules mirror the reducer that projects
// kubernetes_live.platform_resource, resolvePlatformResourceKind and
// isDeniedDynamicPlatformGroup in eshu
// go/internal/reducer/kubernetes/objects (build_platform.go and kinds.go at
// core commit 8d510720b9, eshu-hq/eshu#12661). The reducer quarantines a
// fact that breaks them as input_invalid. The collector applies the same
// rules before it lists a custom resource and again before it emits one, so
// a hostile or malformed CRD (a CompositeResourceDefinition naming
// "secrets" under a custom group, say) is never listed and never becomes a
// fact the reducer must reject. Change them only together with the reducer.

// Platform controller families, the closed family enum of
// kubernetes_live.platform_resource.
const (
	PlatformFamilyArgoCD     = "argocd"
	PlatformFamilyCrossplane = "crossplane"
	PlatformFamilyKarpenter  = "karpenter"
	PlatformFamilyGrafana    = "grafana"
)

const maxPlatformKindLength = 63

var (
	errPlatformGVR      = errors.New("platform resource group/version/resource is incomplete")
	errPlatformFamily   = errors.New("platform resource family is not one of argocd, crossplane, karpenter, grafana")
	errPlatformMismatch = errors.New("platform resource family does not match its resource")
	errPlatformGroup    = errors.New("platform resource group is not authoritative for its resource")
	errPlatformDenied   = errors.New("platform resource is a built-in or reserved resource")
	errPlatformKind     = errors.New("platform resource kind must be non-empty PascalCase of at most 63 ASCII letters or digits")
)

// platformStaticRule is the authority for one static platform resource: the
// family it belongs to, the Kind the reducer derives from the resource, and
// the API groups that may serve it.
type platformStaticRule struct {
	family        string
	kind          string
	exactGroups   []string
	groupSuffixes []string
}

func (r platformStaticRule) allowsGroup(group string) bool {
	for _, exact := range r.exactGroups {
		if group == exact {
			return true
		}
	}
	for _, suffix := range r.groupSuffixes {
		if strings.HasSuffix(group, suffix) && len(group) > len(suffix) {
			return true
		}
	}
	return false
}

// platformStaticRules keys the seven static platform resources by resource
// name. ApplicationSet is not here: it is collected as
// kubernetes_live.gitops_application.
var platformStaticRules = map[string]platformStaticRule{
	"appprojects":       {family: PlatformFamilyArgoCD, kind: "AppProject", exactGroups: []string{"argoproj.io"}},
	"configurations":    {family: PlatformFamilyCrossplane, kind: "Configuration", exactGroups: []string{"pkg.crossplane.io"}},
	"providerconfigs":   {family: PlatformFamilyCrossplane, kind: "ProviderConfig", exactGroups: []string{"pkg.crossplane.io"}, groupSuffixes: []string{".crossplane.io", ".upbound.io"}},
	"nodepools":         {family: PlatformFamilyKarpenter, kind: "NodePool", exactGroups: []string{"karpenter.sh"}},
	"ec2nodeclasses":    {family: PlatformFamilyKarpenter, kind: "EC2NodeClass", exactGroups: []string{"karpenter.k8s.aws"}},
	"grafanadashboards": {family: PlatformFamilyGrafana, kind: "GrafanaDashboard", exactGroups: []string{"grafana.integreatly.org"}},
	"grafanafolders":    {family: PlatformFamilyGrafana, kind: "GrafanaFolder", exactGroups: []string{"grafana.integreatly.org"}},
}

// reservedPlatformResources are the resource names the reducer already maps
// to a non-platform kind; a dynamic Crossplane resource may not reuse them.
var reservedPlatformResources = stringSet(
	"applications", "applicationsets", "cronjobs", "daemonsets", "deployments",
	"externalsecrets", "grpcroutes", "helmreleases", "httproutes", "jobs",
	"kustomizations", "pods", "replicasets", "replicationcontrollers",
	"secretproviderclasses", "statefulsets", "tcproutes", "tlsroutes", "udproutes",
)

// deniedDynamicPlatformResources are core and RBAC resources a dynamic
// Crossplane resource may never name, whatever its API group. The single
// exception is "roles" under an Upbound AWS provider-family group
// (isUpboundAWSManagedGroup): an Upbound IAM Role managed resource
// (iam.aws.upbound.io/roles) is a cloud resource that merely shares the
// RBAC plural, and its status.atProvider.arn is the anchor that joins a
// Crossplane Composite to the IAM role it provisioned. The exception is
// group-qualified so a Kubernetes RBAC Role claim can never ride it.
var deniedDynamicPlatformResources = stringSet(
	"clusterrolebindings", "clusterroles", "configmaps", "horizontalpodautoscalers",
	"ingresses", "namespaces", "networkpolicies", "nodes", "persistentvolumeclaims",
	"persistentvolumes", "poddisruptionbudgets", "rolebindings", "roles", "secrets",
	"serviceaccounts", "services",
)

// isUpboundAWSManagedGroup reports whether group is an Upbound AWS
// provider-family API group: a non-empty service prefix before
// ".aws.upbound.io" (iam.aws.upbound.io) or its namespaced Crossplane v2
// form ".aws.m.upbound.io" (iam.aws.m.upbound.io). The bare provider group
// aws.upbound.io serves ProviderConfigs, never a managed resource, so it
// does not qualify.
func isUpboundAWSManagedGroup(group string) bool {
	lower := strings.ToLower(group)
	for _, suffix := range []string{".aws.upbound.io", ".aws.m.upbound.io"} {
		if strings.HasSuffix(lower, suffix) && len(lower) > len(suffix) {
			return true
		}
	}
	return false
}

// deniedDynamicPlatformGroupRoots are API groups (and their subgroups) the
// dynamic Crossplane path may never use: Kubernetes built-ins and the other
// platform families' own groups.
var deniedDynamicPlatformGroupRoots = []string{
	"k8s.io", "kubernetes.io", "argoproj.io", "karpenter.sh", "karpenter.k8s.aws",
	"grafana.integreatly.org", "external-secrets.io",
}

func stringSet(values ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(values))
	for _, value := range values {
		set[value] = struct{}{}
	}
	return set
}

// isDeniedDynamicPlatformGroup reports whether group is a core group, a
// single-label built-in group (apps, batch, policy), or a denied root.
func isDeniedDynamicPlatformGroup(group string) bool {
	lower := strings.ToLower(group)
	if !strings.Contains(lower, ".") {
		return true
	}
	for _, root := range deniedDynamicPlatformGroupRoots {
		if lower == root || strings.HasSuffix(lower, "."+root) {
			return true
		}
	}
	return false
}

// IsValidPlatformKind reports whether kind is a non-empty PascalCase
// Kubernetes Kind: a leading ASCII uppercase letter followed by ASCII
// letters or digits, at most 63 bytes.
func IsValidPlatformKind(kind string) bool {
	if kind == "" || len(kind) > maxPlatformKindLength || kind[0] < 'A' || kind[0] > 'Z' {
		return false
	}
	for i := 1; i < len(kind); i++ {
		c := kind[i]
		if (c < 'A' || c > 'Z') && (c < 'a' || c > 'z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// ResolvePlatformKind applies the reducer's acceptance rule to one platform
// custom resource and returns the Kind to emit. A static platform resource
// takes the authoritative Kind derived from its resource name and must come
// from its family's API group. Any other resource is accepted only for the
// crossplane family (a Claim or composite resource) under a non-built-in
// API group, with a resource name that is neither reserved nor core, and a
// valid payloadKind.
func ResolvePlatformKind(family, group, resource, payloadKind string) (string, error) {
	switch family {
	case PlatformFamilyArgoCD, PlatformFamilyCrossplane, PlatformFamilyKarpenter, PlatformFamilyGrafana:
	default:
		return "", fmt.Errorf("%w: %q", errPlatformFamily, family)
	}
	if group == "" || resource == "" || strings.TrimSpace(group) != group || strings.TrimSpace(resource) != resource {
		return "", fmt.Errorf("%w: %q/%q", errPlatformGVR, group, resource)
	}
	if rule, static := platformStaticRules[resource]; static {
		if family != rule.family {
			return "", fmt.Errorf("%w: %q belongs to %q, not %q", errPlatformMismatch, resource, rule.family, family)
		}
		if !rule.allowsGroup(group) {
			return "", fmt.Errorf("%w: %q for %q", errPlatformGroup, group, resource)
		}
		return rule.kind, nil
	}
	if family != PlatformFamilyCrossplane {
		return "", fmt.Errorf("%w: %q under family %q", errPlatformMismatch, resource, family)
	}
	if isDeniedDynamicPlatformGroup(group) {
		return "", fmt.Errorf("%w: group %q", errPlatformDenied, group)
	}
	if _, reserved := reservedPlatformResources[resource]; reserved {
		return "", fmt.Errorf("%w: %q", errPlatformDenied, resource)
	}
	if _, denied := deniedDynamicPlatformResources[resource]; denied &&
		(resource != "roles" || !isUpboundAWSManagedGroup(group)) {
		return "", fmt.Errorf("%w: %q", errPlatformDenied, resource)
	}
	if !IsValidPlatformKind(payloadKind) {
		return "", fmt.Errorf("%w: %q", errPlatformKind, payloadKind)
	}
	return payloadKind, nil
}

// ValidateCrossplaneManagedResource validates one operator allowlist entry
// for bounded Crossplane managed-resource GET collection and returns it in
// normalized "<group>/<resource>" form (trimmed, lowercase). An entry is
// admitted only when the platform rules accept its group and resource for
// the crossplane family, so a denied resource ("secrets"), a built-in
// group, or a bare provider group fails closed at config time instead of
// costing an API call at scan time. The placeholder Kind only exercises
// the group and resource rules; the served Kind is resolved per reference
// at collection time.
func ValidateCrossplaneManagedResource(entry string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(entry))
	group, resource, found := strings.Cut(normalized, "/")
	if !found || group == "" || resource == "" || strings.Contains(resource, "/") ||
		strings.ContainsAny(normalized, " \t\r\n") {
		return "", fmt.Errorf("crossplane managed resource must be <group>/<resource>: %w", errPlatformGVR)
	}
	if _, err := ResolvePlatformKind(PlatformFamilyCrossplane, group, resource, "ManagedResource"); err != nil {
		return "", err
	}
	return group + "/" + resource, nil
}

// PlatformProviderConfigGroup reports whether group may serve Crossplane
// ProviderConfigs: pkg.crossplane.io, or a provider group under
// .crossplane.io or .upbound.io (aws.upbound.io, helm.crossplane.io).
func PlatformProviderConfigGroup(group string) bool {
	return platformStaticRules["providerconfigs"].allowsGroup(group)
}
