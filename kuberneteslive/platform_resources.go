// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"context"
	"fmt"
	"log/slog"
	"reflect"
	"regexp"
	"strings"

	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/redact"
)

// Platform controller resources (eshu-hq/eshu-collector-kubernetes-live#48):
// Argo CD AppProjects, Crossplane Configurations, ProviderConfigs and
// dynamic Claims/XRs, Karpenter NodePools and EC2NodeClasses, and Grafana
// Operator dashboards and folders. Each one becomes one
// kubernetes_live.platform_resource fact that carries identity, labels,
// condition type/status/reason, and a small typed summary. No spec blob, no
// Secret value, no condition message, no dashboard JSON, and no URL
// credential is ever part of it.

// Platform resource fact kind and schema version. The kind is the published
// factschema wire kind.
const (
	KubernetesPlatformResourceFactKind      = sdkfactschema.FactKindKubernetesLivePlatformResource
	KubernetesPlatformResourceSchemaVersion = KubernetesObjectSchemaVersion

	// maxPlatformSummaryEntries bounds every emitted list so one runaway CR
	// cannot grow a fact without limit.
	maxPlatformSummaryEntries = 100
)

// Resource scope labels for the platform families, a closed enum like the
// labels in types.go and optional_crds.go. Crossplane Claims and composite
// resources share two fixed scopes: a scope never carries a group, plural, or
// Kind from the cluster.
const (
	ResourceScopeAppProjects                = "appprojects"
	ResourceScopeCrossplaneConfigurations   = "configurations"
	ResourceScopeCrossplaneProviderConfigs  = "providerconfigs"
	ResourceScopeCrossplaneXRDs             = "compositeresourcedefinitions"
	ResourceScopeCrossplaneClaims           = "crossplane_claims"
	ResourceScopeCrossplaneComposites       = "crossplane_composites"
	ResourceScopeCrossplaneManagedResources = "crossplane_managed_resources"
	ResourceScopeNodePools                  = "nodepools"
	ResourceScopeEC2NodeClasses             = "ec2nodeclasses"
	ResourceScopeGrafanaDashboards          = "grafanadashboards"
	ResourceScopeGrafanaFolders             = "grafanafolders"
)

// PlatformResourceObject is the metadata-only view of one platform custom
// resource. Meta carries the served group, version, and resource. Kind is
// authoritative for the seven static resources (the encoder derives it from
// the resource) and is the XRD-declared kind for a dynamic Claim or XR.
// Exactly the summary matching Family may be set; a summary for another
// family is ignored.
type PlatformResourceObject struct {
	Meta       ObjectMeta
	Family     string
	Kind       string
	Conditions []ConditionSummary
	// CorrelationAnchors are extra join keys emitted beside the object ID
	// in the fact's correlation_anchors. A Crossplane managed resource
	// carries its cloud ARN (status.atProvider.arn) here; every other
	// platform resource leaves it empty.
	CorrelationAnchors []string
	ArgoCD             *PlatformArgoCDSummary
	Crossplane         *PlatformCrossplaneSummary
	Karpenter          *PlatformKarpenterSummary
	Grafana            *PlatformGrafanaSummary
}

// Managed-resource skip reasons, counted in
// CrossplaneManagedResourceStats.Skipped for operator logs.
const (
	// ManagedResourceSkipNotAllowlisted means the referenced
	// group/resource is not in the operator allowlist, so no GET was made.
	ManagedResourceSkipNotAllowlisted = "not_allowlisted"
	// ManagedResourceSkipForbidden means the identity may not GET the
	// referenced managed resource (or discovery for its group forbade it).
	ManagedResourceSkipForbidden = "forbidden"
	// ManagedResourceSkipNotFound means the referenced managed resource no
	// longer exists.
	ManagedResourceSkipNotFound = "not_found"
	// ManagedResourceSkipCapExceeded means a per-Composite or per-scan cap
	// stopped the reference from being fetched.
	ManagedResourceSkipCapExceeded = "cap_exceeded"
	// ManagedResourceSkipInvalidRef means the reference could not be
	// resolved to a served, platform-accepted resource.
	ManagedResourceSkipInvalidRef = "invalid_ref"
	// ManagedResourceSkipFetchFailed means the GET or its discovery failed
	// for a reason other than forbidden or not found.
	ManagedResourceSkipFetchFailed = "fetch_failed"
)

// CrossplaneManagedResourceStats counts one scan's bounded managed-resource
// GET outcomes. It is reported only when the operator allowlist is
// non-empty.
type CrossplaneManagedResourceStats struct {
	// RefsSeen counts every resourceRefs entry read from a Composite,
	// duplicates and over-cap entries included.
	RefsSeen int
	// Fetched counts managed resources read with a successful GET.
	Fetched int
	// ARNAnchored counts fetched resources whose status.atProvider.arn
	// was an AWS ARN emitted as a correlation anchor.
	ARNAnchored int
	// Skipped counts references not fetched, by ManagedResourceSkip*
	// reason, counted once per unique reference (per entry past a cap).
	Skipped map[string]int
}

// PlatformArgoCDSummary is the metadata-only view of an AppProject. Roles
// and destinations are counts only: role policies and JWT tokens never leave
// the cluster. SourceRepos are raw here and sanitized at emission. The
// free-text spec.description is deliberately not carried: prose can hold a
// credential no URL scrubber would recognize.
type PlatformArgoCDSummary struct {
	SourceRepos                   []string
	DestinationCount              *int32
	RoleCount                     *int32
	ClusterResourceWhitelistCount *int32
}

// PlatformCrossplaneSummary is the metadata-only view of a Crossplane
// Configuration, ProviderConfig, or dynamic Claim/XR. CredentialSecretName
// is the NAME of the Secret a ProviderConfig references, never its value,
// key, or namespace.
type PlatformCrossplaneSummary struct {
	PackageRef           string
	DependsOnRefs        []string
	ProviderRefName      string
	CredentialSecretName string
	ClaimRefName         string
	CompositeRefName     string
}

// PlatformKarpenterSummary is the metadata-only view of a NodePool or
// EC2NodeClass. Node user data is never read.
type PlatformKarpenterSummary struct {
	NodeClassRef     string
	AMISelectorAlias string
	RoleName         string
	RequirementKeys  []string
	LimitKeys        []string
	DisruptionPolicy string
}

// PlatformGrafanaSummary is the metadata-only view of a GrafanaDashboard or
// GrafanaFolder. Dashboard JSON, content, and datasource settings are never
// read.
type PlatformGrafanaSummary struct {
	DashboardUID           string
	FolderRef              string
	InstanceSelectorLabels map[string]string
}

// NewPlatformResourceEnvelope builds the kubernetes_live.platform_resource
// fact. It returns an error, instead of a fact the reducer would quarantine
// as input_invalid, when the family, group, resource, or kind break the
// reducer's acceptance rules (ResolvePlatformKind).
func NewPlatformResourceEnvelope(fc ObjectFactContext, object PlatformResourceObject) (Envelope, error) {
	group := strings.TrimSpace(object.Meta.APIGroup)
	resource := strings.TrimSpace(object.Meta.Resource)
	kind, err := ResolvePlatformKind(object.Family, group, resource, object.Kind)
	if err != nil {
		return Envelope{}, fmt.Errorf("%s: %w", KubernetesPlatformResourceFactKind, err)
	}
	return fc.objectEnvelope(object.Meta, KubernetesPlatformResourceFactKind, func(base objectBase) (map[string]any, error) {
		payload := kuberneteslivev1.PlatformResource{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: *base.gvr,
			Family: object.Family, Kind: kind,
			Labels:             sortedStringMap(object.Meta.Labels),
			Conditions:         conditionSummaries(object.Conditions),
			CorrelationAnchors: anchors(base.objectID, object.CorrelationAnchors...),
		}
		switch object.Family {
		case PlatformFamilyArgoCD:
			payload.ArgoCD = argoCDSummary(object.ArgoCD)
		case PlatformFamilyCrossplane:
			payload.Crossplane = crossplaneSummary(object.Crossplane)
		case PlatformFamilyKarpenter:
			payload.Karpenter = karpenterSummary(object.Karpenter)
		case PlatformFamilyGrafana:
			payload.Grafana = grafanaSummary(object.Grafana)
		}
		return sdkfactschema.EncodeKubernetesLivePlatformResource(payload)
	})
}

// boundedStrings sorts, deduplicates, and caps values; nil when none remain.
func boundedStrings(values []string) []string {
	out := sortedUniqueStrings(values)
	if len(out) > maxPlatformSummaryEntries {
		out = out[:maxPlatformSummaryEntries]
	}
	return out
}

func argoCDSummary(in *PlatformArgoCDSummary) *kuberneteslivev1.PlatformResourceArgoCDSummary {
	if in == nil {
		return nil
	}
	repos := make([]string, 0, len(in.SourceRepos))
	for _, repo := range in.SourceRepos {
		repos = append(repos, redact.RepoURL(repo))
	}
	out := &kuberneteslivev1.PlatformResourceArgoCDSummary{
		SourceRepos:                   boundedStrings(repos),
		DestinationCount:              copyInt32(in.DestinationCount),
		RoleCount:                     copyInt32(in.RoleCount),
		ClusterResourceWhitelistCount: copyInt32(in.ClusterResourceWhitelistCount),
	}
	if reflect.DeepEqual(*out, kuberneteslivev1.PlatformResourceArgoCDSummary{}) {
		return nil
	}
	return out
}

func crossplaneSummary(in *PlatformCrossplaneSummary) *kuberneteslivev1.PlatformResourceCrossplaneSummary {
	if in == nil {
		return nil
	}
	refs := make([]string, 0, len(in.DependsOnRefs))
	for _, ref := range in.DependsOnRefs {
		refs = append(refs, sanitizePackageRef(ref))
	}
	out := &kuberneteslivev1.PlatformResourceCrossplaneSummary{
		PackageRef:           optionalString(sanitizePackageRef(in.PackageRef)),
		DependsOnRefs:        boundedStrings(refs),
		ProviderRefName:      optionalString(in.ProviderRefName),
		CredentialSecretName: optionalString(in.CredentialSecretName),
		ClaimRefName:         optionalString(in.ClaimRefName),
		CompositeRefName:     optionalString(in.CompositeRefName),
	}
	if reflect.DeepEqual(*out, kuberneteslivev1.PlatformResourceCrossplaneSummary{}) {
		return nil
	}
	return out
}

// ociReference is the shape of a scheme-less Crossplane package reference:
// registry host with an optional port, one or more path segments, and an
// optional tag. It is an allowlist on purpose. Anything outside it (userinfo,
// a query, a ";" matrix parameter, a "%40", a fragment) is not provably free
// of a credential, so the reference is dropped.
var ociReference = regexp.MustCompile(`^[A-Za-z0-9.-]+(?::[0-9]{1,5})?(?:/[A-Za-z0-9._-]+)+(?::[A-Za-z0-9._-]+)?$`)

// ociDigest is the digest a package reference may end in.
var ociDigest = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// sanitizePackageRef returns a Crossplane package reference with every
// credential removed, or "" when it cannot prove the reference clean. A
// trailing @sha256:<64 lowercase hex> digest is split off and kept only when
// well formed. A URL form (oci://, https://) then goes through
// redact.RepoURL, as GitOps chart references do; a scheme-less form must
// match ociReference exactly.
func sanitizePackageRef(ref string) string {
	trimmed := strings.TrimSpace(ref)
	digest := ""
	if at := strings.LastIndex(trimmed, "@"); at >= 0 && strings.HasPrefix(trimmed[at+1:], "sha256:") {
		if !ociDigest.MatchString(trimmed[at+1:]) {
			return ""
		}
		trimmed, digest = trimmed[:at], trimmed[at:]
	}
	if strings.Contains(trimmed, "://") {
		trimmed = redact.RepoURL(trimmed)
	} else if !ociReference.MatchString(trimmed) {
		return ""
	}
	if trimmed == "" {
		return ""
	}
	return trimmed + digest
}

func karpenterSummary(in *PlatformKarpenterSummary) *kuberneteslivev1.PlatformResourceKarpenterSummary {
	if in == nil {
		return nil
	}
	out := &kuberneteslivev1.PlatformResourceKarpenterSummary{
		NodeClassRef:     optionalString(in.NodeClassRef),
		AMISelectorAlias: optionalString(in.AMISelectorAlias),
		RoleName:         optionalString(in.RoleName),
		RequirementKeys:  boundedStrings(in.RequirementKeys),
		LimitKeys:        boundedStrings(in.LimitKeys),
		DisruptionPolicy: optionalString(in.DisruptionPolicy),
	}
	if len(out.RequirementKeys) == 0 && len(out.LimitKeys) == 0 &&
		out.NodeClassRef == nil && out.AMISelectorAlias == nil && out.RoleName == nil && out.DisruptionPolicy == nil {
		return nil
	}
	return out
}

func grafanaSummary(in *PlatformGrafanaSummary) *kuberneteslivev1.PlatformResourceGrafanaSummary {
	if in == nil {
		return nil
	}
	out := &kuberneteslivev1.PlatformResourceGrafanaSummary{
		DashboardUID:           optionalString(in.DashboardUID),
		FolderRef:              optionalString(in.FolderRef),
		InstanceSelectorLabels: sortedStringMap(in.InstanceSelectorLabels),
	}
	if out.DashboardUID == nil && out.FolderRef == nil && len(out.InstanceSelectorLabels) == 0 {
		return nil
	}
	return out
}

// logManagedResources writes one structured line with the bounded
// managed-resource GET counts, so an operator can tell how many referenced
// managed resources were read, ARN-anchored, or skipped (and why) without
// decoding facts.
func (b *generationBuilder) logManagedResources(ctx context.Context, stats *CrossplaneManagedResourceStats) {
	if b.source == nil || b.source.Logger == nil || stats == nil {
		return
	}
	b.source.Logger.InfoContext(ctx, "kubernetes live crossplane managed resource fetch",
		slog.String("phase", "discovery"),
		slog.String("cluster_id", b.target.ClusterID),
		slog.Int("refs_seen", stats.RefsSeen),
		slog.Int("fetched", stats.Fetched),
		slog.Int("arn_anchored", stats.ARNAnchored),
		slog.Int(ManagedResourceSkipNotAllowlisted, stats.Skipped[ManagedResourceSkipNotAllowlisted]),
		slog.Int(ManagedResourceSkipForbidden, stats.Skipped[ManagedResourceSkipForbidden]),
		slog.Int(ManagedResourceSkipNotFound, stats.Skipped[ManagedResourceSkipNotFound]),
		slog.Int(ManagedResourceSkipCapExceeded, stats.Skipped[ManagedResourceSkipCapExceeded]),
		slog.Int(ManagedResourceSkipInvalidRef, stats.Skipped[ManagedResourceSkipInvalidRef]),
		slog.Int(ManagedResourceSkipFetchFailed, stats.Skipped[ManagedResourceSkipFetchFailed]),
	)
}

// appendPlatformResources emits one fact per platform resource and indexes
// each for UID lookups like every other observed object.
func (b *generationBuilder) appendPlatformResources(ctx context.Context, fc ObjectFactContext, objects []PlatformResourceObject) error {
	for _, object := range objects {
		b.indexObject(object.Meta)
		envelope, err := NewPlatformResourceEnvelope(fc, object)
		if err != nil {
			return err
		}
		b.append(ctx, envelope)
	}
	return nil
}
