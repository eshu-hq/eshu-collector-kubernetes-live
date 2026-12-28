// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"context"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"

	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/redact"
)

// Optional CRD facts (eshu-hq/eshu-collector-kubernetes-live#40): the neutral
// views of External Secrets Operator ExternalSecrets, Secrets Store CSI
// SecretProviderClasses, Gateway API routes, and Argo CD / Flux applications,
// and the builder pass that turns them into facts. The client-go adapter
// discovers which of these families a cluster serves; an unserved family is
// skipped silently, a forbidden or undiscoverable one becomes a scoped
// warning and a partial generation.

// Optional CRD fact kinds. Each value is the published factschema wire kind;
// all three are at KubernetesObjectSchemaVersion.
const (
	KubernetesExternalSecretFactKind    = sdkfactschema.FactKindKubernetesLiveExternalSecret
	KubernetesGatewayRouteFactKind      = sdkfactschema.FactKindKubernetesLiveGatewayRoute
	KubernetesGitOpsApplicationFactKind = sdkfactschema.FactKindKubernetesLiveGitOpsApplication
)

// Resource scope labels for the optional CRD families, a closed enum like the
// labels in types.go.
const (
	ResourceScopeExternalSecrets       = "externalsecrets"
	ResourceScopeSecretStores          = "secretstores"
	ResourceScopeClusterSecretStores   = "clustersecretstores"
	ResourceScopeSecretProviderClasses = "secretproviderclasses"
	ResourceScopeGateways              = "gateways"
	ResourceScopeHTTPRoutes            = "httproutes"
	ResourceScopeGRPCRoutes            = "grpcroutes"
	ResourceScopeArgoApplications      = "applications"
	ResourceScopeArgoApplicationSets   = "applicationsets"
	ResourceScopeFluxKustomizations    = "kustomizations"
	ResourceScopeFluxHelmReleases      = "helmreleases"
)

// WarningDiscoveryFailed means API discovery for a served optional group
// failed (for example a broken aggregated APIService), so the family could
// not be listed. Other families still collect and the generation is partial.
const WarningDiscoveryFailed = "discovery_failed"

// Optional resource probe outcomes, reported per family for operator logs.
const (
	OptionalProbeServed          = "served"
	OptionalProbeAbsent          = "absent"
	OptionalProbeForbidden       = "forbidden"
	OptionalProbeDiscoveryFailed = "discovery_failed"
	OptionalProbePartial         = "partial"
	// OptionalProbeRejected means a discovered Crossplane XRD named a
	// resource the platform rules refuse (a built-in group, a core resource,
	// or an invalid Kind), so it was never listed.
	OptionalProbeRejected = "rejected"
)

// ExternalSecret provider resolution outcomes
// (eshu-hq/eshu-collector-kubernetes-live#45). The adapter counts one outcome
// per ExternalSecret it tried to resolve from SecretStore and
// ClusterSecretStore metadata; every outcome but resolved leaves Provider
// empty, so downstream bridges fail closed.
const (
	// ProviderResolutionResolved means every store the ExternalSecret names
	// was found and all of them name the same single provider.
	ProviderResolutionResolved = "resolved"
	// ProviderResolutionStoreNotFound means a named store was not listed: it
	// does not exist, its kind is not served, or its list was forbidden or
	// partial.
	ProviderResolutionStoreNotFound = "store_not_found"
	// ProviderResolutionProviderAmbiguous means a named store's spec.provider
	// has zero or several keys, or a key that does not match the lowercase
	// alphanumeric provider key shape (^[a-z][a-z0-9]{0,31}$).
	ProviderResolutionProviderAmbiguous = "provider_ambiguous"
	// ProviderResolutionMixedStores means the ExternalSecret's stores name
	// different providers.
	ProviderResolutionMixedStores = "mixed_stores"
	// ProviderResolutionUnsupportedRef means a store reference cannot be
	// resolved from store metadata: a generator source, an unknown store
	// kind, or a store reference with no name.
	ProviderResolutionUnsupportedRef = "unsupported_ref"
)

// OptionalResources is one snapshot's optional CRD observations.
type OptionalResources struct {
	ExternalSecrets    []ExternalSecretObject
	GatewayRoutes      []GatewayRouteObject
	GitOpsApplications []GitOpsApplicationObject
	// PlatformResources are the Argo CD, Crossplane, Karpenter, and Grafana
	// platform custom resources (platform_resources.go).
	PlatformResources []PlatformResourceObject
	// Gaps are the served families that could not be read fully. Each one
	// becomes a scoped warning and marks the generation partial.
	Gaps []OptionalResourceGap
	// Probes report every family's discovery outcome, absent ones included,
	// so an operator can tell "not installed" from "forbidden".
	Probes []OptionalResourceProbe
	// ProviderResolutions counts ExternalSecret provider resolution outcomes
	// (the ProviderResolution* values) for operator logs. Nil when no
	// ExternalSecret needed one.
	ProviderResolutions map[string]int
}

// OptionalResourceGap is one family the snapshot could not read fully.
type OptionalResourceGap struct {
	ResourceScope string
	Reason        string
}

// OptionalResourceProbe is one family's discovery outcome.
type OptionalResourceProbe struct {
	ResourceScope string
	GroupVersion  string
	Outcome       string
}

// ExternalSecretObject is the metadata-only view of one ExternalSecret or
// SecretProviderClass. It carries remote key REFERENCES and Secret NAMES,
// never a fetched value, a template, or provider parameters.
type ExternalSecretObject struct {
	Meta       ObjectMeta
	SourceKind string
	// TargetSecretName is the one Secret the binding writes: an
	// ExternalSecret's spec.target.name (default metadata.name), or a
	// SecretProviderClass's secretObjects[].secretName when it declares
	// exactly one.
	TargetSecretName string
	// SecretNames are every Secret NAME the binding writes; each becomes an
	// inferred secret_metadata reference.
	SecretNames []string
	StoreName   string
	StoreKind   string
	// Provider is the backing provider name. A SecretProviderClass carries
	// its own spec.provider; an ExternalSecret's is resolved from the single
	// top-level spec.provider key of the SecretStore or ClusterSecretStore it
	// names, and stays empty (fail closed) when that is unknown or ambiguous.
	Provider        string
	RemoteRefs      []ExternalSecretRemoteRefSummary
	RefreshInterval string
	SyncStatus      string
}

// ExternalSecretRemoteRefSummary is one remote key reference.
type ExternalSecretRemoteRefSummary struct {
	RemoteKey string
	Property  string
	SecretKey string
	Version   string
}

// GatewayRouteObject is the metadata-only view of one Gateway API route with
// its parent Gateways' class, addresses, and listener certificate NAMES
// already resolved by the adapter.
type GatewayRouteObject struct {
	Meta                  ObjectMeta
	RouteKind             string
	GatewayClassName      string
	Hostnames             []string
	LoadBalancerIngresses []string
	ParentRefs            []GatewayParentRefSummary
	BackendRefs           []GatewayBackendRefSummary
	Paths                 []string
	TLSSecretNames        []string
}

// GatewayParentRefSummary is one route parentRefs entry with Gateway API
// defaults resolved. Group "" is the explicit core group (a GAMMA Service
// parent), not a missing value.
type GatewayParentRefSummary struct {
	Group, Kind, Namespace, Name, SectionName string
}

// GatewayBackendRefSummary is one route backendRefs entry.
type GatewayBackendRefSummary struct {
	Group, Kind, Namespace, Name string
	Port, Weight                 *int32
}

// GitOpsApplicationObject is the metadata-only view of one Argo CD
// Application or ApplicationSet, or Flux Kustomization or HelmRelease. URLs
// are raw here and sanitized by redact.RepoURL at emission.
type GitOpsApplicationObject struct {
	Meta                 ObjectMeta
	ControllerKind       string
	RepoURL              string
	Path                 string
	Chart                string
	TargetRevision       string
	SyncedRevision       string
	SyncStatus           string
	HealthStatus         string
	DestinationServer    string
	DestinationNamespace string
	TrackingID           string
	Project              string
}

// collectOptionalResources lists the served optional CRD families, records
// their gaps, and emits one fact per object. ExternalSecret and
// SecretProviderClass target Secret names join the secret-metadata pass.
func (b *generationBuilder) collectOptionalResources(ctx context.Context, client Client) error {
	var resources OptionalResources
	err := b.source.recordAPICall(ctx, "list_optional_resources", func(ctx context.Context) error {
		var listErr error
		resources, listErr = client.ListOptionalResources(ctx)
		return listErr
	})
	if err != nil {
		return fmt.Errorf("list optional resources: %w", err)
	}
	b.logOptionalProbes(ctx, resources.Probes)
	b.logProviderResolutions(ctx, resources.ProviderResolutions)
	for _, gap := range resources.Gaps {
		if err := b.markPartial(ctx, gap.ResourceScope, true, gap.Reason); err != nil {
			return err
		}
	}
	fc := b.factContext()
	for _, binding := range resources.ExternalSecrets {
		identity := b.indexObject(binding.Meta)
		envelope, err := NewExternalSecretEnvelope(fc, binding)
		if err != nil {
			return err
		}
		b.append(ctx, envelope)
		b.addSecretReferences(identity, sortedUniqueStrings(append([]string{binding.TargetSecretName}, binding.SecretNames...)))
	}
	for _, route := range resources.GatewayRoutes {
		b.indexObject(route.Meta)
		envelope, err := NewGatewayRouteEnvelope(fc, route)
		if err != nil {
			return err
		}
		b.append(ctx, envelope)
	}
	for _, application := range resources.GitOpsApplications {
		b.indexObject(application.Meta)
		envelope, err := NewGitOpsApplicationEnvelope(fc, application)
		if err != nil {
			return err
		}
		b.append(ctx, envelope)
	}
	return b.appendPlatformResources(ctx, fc, resources.PlatformResources)
}

// logOptionalProbes writes one structured line per optional family so an
// operator can see which CRDs were served, absent, forbidden, or failed
// discovery without decoding facts.
func (b *generationBuilder) logOptionalProbes(ctx context.Context, probes []OptionalResourceProbe) {
	if b.source == nil || b.source.Logger == nil {
		return
	}
	for _, probe := range probes {
		b.source.Logger.InfoContext(ctx, "kubernetes live optional resource probe",
			slog.String("phase", "discovery"),
			slog.String("cluster_id", b.target.ClusterID),
			slog.String("resource_scope", probe.ResourceScope),
			slog.String("group_version", probe.GroupVersion),
			slog.String("outcome", probe.Outcome),
		)
	}
}

// logProviderResolutions writes one structured line with the ExternalSecret
// provider resolution counts, so an operator can tell why external_secret
// facts carry no provider (store not found, ambiguous, mixed, unsupported)
// without decoding facts.
func (b *generationBuilder) logProviderResolutions(ctx context.Context, counts map[string]int) {
	if b.source == nil || b.source.Logger == nil || len(counts) == 0 {
		return
	}
	b.source.Logger.InfoContext(ctx, "kubernetes live external secret provider resolution",
		slog.String("phase", "discovery"),
		slog.String("cluster_id", b.target.ClusterID),
		slog.Int(ProviderResolutionResolved, counts[ProviderResolutionResolved]),
		slog.Int(ProviderResolutionStoreNotFound, counts[ProviderResolutionStoreNotFound]),
		slog.Int(ProviderResolutionProviderAmbiguous, counts[ProviderResolutionProviderAmbiguous]),
		slog.Int(ProviderResolutionMixedStores, counts[ProviderResolutionMixedStores]),
		slog.Int(ProviderResolutionUnsupportedRef, counts[ProviderResolutionUnsupportedRef]),
	)
}

// NewExternalSecretEnvelope builds the kubernetes_live.external_secret fact.
func NewExternalSecretEnvelope(fc ObjectFactContext, binding ExternalSecretObject) (Envelope, error) {
	return fc.objectEnvelope(binding.Meta, KubernetesExternalSecretFactKind, func(base objectBase) (map[string]any, error) {
		refs, remoteKeys := externalSecretRemoteRefs(binding.RemoteRefs)
		return sdkfactschema.EncodeKubernetesLiveExternalSecret(kuberneteslivev1.ExternalSecret{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			SourceKind:         optionalString(binding.SourceKind),
			TargetSecretName:   optionalString(binding.TargetSecretName),
			StoreName:          optionalString(binding.StoreName),
			StoreKind:          optionalString(binding.StoreKind),
			Provider:           optionalString(binding.Provider),
			RemoteRefs:         refs,
			RefreshInterval:    optionalString(binding.RefreshInterval),
			SyncStatus:         optionalString(binding.SyncStatus),
			Labels:             sortedStringMap(binding.Meta.Labels),
			CorrelationAnchors: anchors(base.objectID, remoteKeys...),
		})
	})
}

// externalSecretRemoteRefs sorts and deduplicates remote refs by their full
// tuple and returns the remote keys for correlation anchors.
func externalSecretRemoteRefs(refs []ExternalSecretRemoteRefSummary) ([]kuberneteslivev1.ExternalSecretRemoteRef, []string) {
	seen := make(map[ExternalSecretRemoteRefSummary]struct{}, len(refs))
	unique := make([]ExternalSecretRemoteRefSummary, 0, len(refs))
	for _, ref := range refs {
		ref = ExternalSecretRemoteRefSummary{
			RemoteKey: strings.TrimSpace(ref.RemoteKey), Property: strings.TrimSpace(ref.Property),
			SecretKey: strings.TrimSpace(ref.SecretKey), Version: strings.TrimSpace(ref.Version),
		}
		if ref == (ExternalSecretRemoteRefSummary{}) {
			continue
		}
		if _, dup := seen[ref]; dup {
			continue
		}
		seen[ref] = struct{}{}
		unique = append(unique, ref)
	}
	if len(unique) == 0 {
		return nil, nil
	}
	sort.Slice(unique, func(i, j int) bool {
		return joinKey(unique[i].RemoteKey, unique[i].Property, unique[i].SecretKey, unique[i].Version) <
			joinKey(unique[j].RemoteKey, unique[j].Property, unique[j].SecretKey, unique[j].Version)
	})
	out := make([]kuberneteslivev1.ExternalSecretRemoteRef, 0, len(unique))
	keys := make([]string, 0, len(unique))
	for _, ref := range unique {
		out = append(out, kuberneteslivev1.ExternalSecretRemoteRef{
			RemoteKey: optionalString(ref.RemoteKey), Property: optionalString(ref.Property),
			SecretKey: optionalString(ref.SecretKey), Version: optionalString(ref.Version),
		})
		keys = append(keys, ref.RemoteKey)
	}
	return out, keys
}

// NewGatewayRouteEnvelope builds the kubernetes_live.gateway_route fact.
func NewGatewayRouteEnvelope(fc ObjectFactContext, route GatewayRouteObject) (Envelope, error) {
	return fc.objectEnvelope(route.Meta, KubernetesGatewayRouteFactKind, func(base objectBase) (map[string]any, error) {
		hostnames := sortedUniqueStrings(route.Hostnames)
		return sdkfactschema.EncodeKubernetesLiveGatewayRoute(kuberneteslivev1.GatewayRoute{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			RouteKind:             optionalString(route.RouteKind),
			GatewayClassName:      optionalString(route.GatewayClassName),
			Hostnames:             hostnames,
			LoadBalancerIngresses: sortedUniqueStrings(route.LoadBalancerIngresses),
			ParentRefs:            gatewayParentRefs(route.ParentRefs),
			BackendRefs:           gatewayBackendRefs(route.BackendRefs),
			Paths:                 sortedUniqueStrings(route.Paths),
			TLSSecretNames:        sortedUniqueStrings(route.TLSSecretNames),
			Labels:                sortedStringMap(route.Meta.Labels),
			CorrelationAnchors:    anchors(base.objectID, hostnames...),
		})
	})
}

// gatewayParentRefs sorts and deduplicates parent refs. Group arrives with
// its Gateway API default already resolved, so it is always emitted: an empty
// Group is the explicit core group (a GAMMA Service parent) and is written as
// "", never dropped to absent where a reader would default it to
// gateway.networking.k8s.io.
func gatewayParentRefs(refs []GatewayParentRefSummary) []kuberneteslivev1.GatewayParentRef {
	byKey := make(map[string]GatewayParentRefSummary, len(refs))
	for _, ref := range refs {
		byKey[joinKey(ref.Group, ref.Kind, ref.Namespace, ref.Name, ref.SectionName)] = ref
	}
	keys := sortedKeys(byKey)
	if len(keys) == 0 {
		return nil
	}
	out := make([]kuberneteslivev1.GatewayParentRef, 0, len(keys))
	for _, key := range keys {
		ref := byKey[key]
		out = append(out, kuberneteslivev1.GatewayParentRef{
			Group: stringPtr(strings.TrimSpace(ref.Group)), Kind: optionalString(ref.Kind),
			Namespace: optionalString(ref.Namespace), Name: optionalString(ref.Name),
			SectionName: optionalString(ref.SectionName),
		})
	}
	return out
}

// gatewayBackendRefs sorts and deduplicates backend refs. An empty Group is
// the core API group in Gateway API and is emitted as absent.
func gatewayBackendRefs(refs []GatewayBackendRefSummary) []kuberneteslivev1.GatewayBackendRef {
	byKey := make(map[string]GatewayBackendRefSummary, len(refs))
	for _, ref := range refs {
		byKey[joinKey(ref.Group, ref.Kind, ref.Namespace, ref.Name, int32Text(ref.Port), int32Text(ref.Weight))] = ref
	}
	keys := sortedKeys(byKey)
	if len(keys) == 0 {
		return nil
	}
	out := make([]kuberneteslivev1.GatewayBackendRef, 0, len(keys))
	for _, key := range keys {
		ref := byKey[key]
		out = append(out, kuberneteslivev1.GatewayBackendRef{
			Group: optionalString(ref.Group), Kind: optionalString(ref.Kind),
			Namespace: optionalString(ref.Namespace), Name: optionalString(ref.Name),
			Port: copyInt32(ref.Port), Weight: copyInt32(ref.Weight),
		})
	}
	return out
}

// NewGitOpsApplicationEnvelope builds the kubernetes_live.gitops_application
// fact. RepoURL and DestinationServer pass redact.RepoURL, which strips
// userinfo, the whole query string, the fragment, and path matrix parameters,
// so an embedded token never reaches a fact. Chart passes it too, always: a
// Flux HelmRelease chart can be an `oci://` reference, a bare registry path,
// or an encoded `%40` userinfo shape, and a bare chart name (`redis`,
// `./charts/redis`) comes back from RepoURL unchanged.
func NewGitOpsApplicationEnvelope(fc ObjectFactContext, application GitOpsApplicationObject) (Envelope, error) {
	return fc.objectEnvelope(application.Meta, KubernetesGitOpsApplicationFactKind, func(base objectBase) (map[string]any, error) {
		return sdkfactschema.EncodeKubernetesLiveGitOpsApplication(kuberneteslivev1.GitOpsApplication{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			ControllerKind:       optionalString(application.ControllerKind),
			RepoURL:              optionalString(redact.RepoURL(application.RepoURL)),
			Path:                 optionalString(application.Path),
			Chart:                optionalString(redact.RepoURL(application.Chart)),
			TargetRevision:       optionalString(application.TargetRevision),
			SyncedRevision:       optionalString(application.SyncedRevision),
			SyncStatus:           optionalString(application.SyncStatus),
			HealthStatus:         optionalString(application.HealthStatus),
			DestinationServer:    optionalString(redact.RepoURL(application.DestinationServer)),
			DestinationNamespace: optionalString(application.DestinationNamespace),
			TrackingID:           optionalString(application.TrackingID),
			Project:              optionalString(application.Project),
			Labels:               sortedStringMap(application.Meta.Labels),
			CorrelationAnchors:   anchors(base.objectID, application.TrackingID),
		})
	})
}

// joinKey joins parts with NUL so no part can collide with another.
func joinKey(parts ...string) string {
	return strings.Join(parts, "\x00")
}

// sortedKeys returns the map's keys in sorted order.
func sortedKeys[V any](values map[string]V) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

// int32Text renders an optional int32 for sort keys; nil sorts first.
func int32Text(value *int32) string {
	if value == nil {
		return ""
	}
	return strconv.FormatInt(int64(*value), 10)
}

// copyInt32 returns a copy of an optional int32 so payloads never alias input.
func copyInt32(value *int32) *int32 {
	if value == nil {
		return nil
	}
	return int32Ptr(*value)
}

// stringPtr returns a pointer to a copy of value, including "".
func stringPtr(value string) *string {
	return &value
}
