// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"context"
	"sort"
	"strings"
)

// This file is new in eshu-hq/eshu-collector-kubernetes-live#39: the neutral,
// metadata-only views of the core object families the collector lists beyond
// the in-tree port, and the builder pass that turns them into facts.

// Resource scope labels for the #39 core object families. Like the labels in
// types.go they are a closed, low-cardinality enum for warning evidence.
const (
	// ResourceScopeNodes labels Node list work.
	ResourceScopeNodes = "nodes"
	// ResourceScopePersistentVolumeClaims labels PersistentVolumeClaim list work.
	ResourceScopePersistentVolumeClaims = "persistentvolumeclaims"
	// ResourceScopePersistentVolumes labels PersistentVolume list work.
	ResourceScopePersistentVolumes = "persistentvolumes"
	// ResourceScopeConfigMaps labels ConfigMap list work.
	ResourceScopeConfigMaps = "configmaps"
	// ResourceScopeNetworkPolicies labels NetworkPolicy list work.
	ResourceScopeNetworkPolicies = "networkpolicies"
	// ResourceScopeHorizontalPodAutoscalers labels HorizontalPodAutoscaler list
	// work.
	ResourceScopeHorizontalPodAutoscalers = "horizontalpodautoscalers"
	// ResourceScopePodDisruptionBudgets labels PodDisruptionBudget list work.
	ResourceScopePodDisruptionBudgets = "poddisruptionbudgets"
)

// WarningResourceUnavailable means the API server does not serve a resource
// family at the version the collector lists (a NotFound on the list call, for
// example autoscaling/v2 on a cluster without it). Collection continues for
// other families and the generation is marked partial.
const WarningResourceUnavailable = "resource_unavailable"

// ConditionSummary is one object condition's type, status, and reason. The
// free-text message is never collected: it can carry arbitrary detail.
type ConditionSummary struct {
	Type   string
	Status string
	Reason string
}

// PodSecurityContext is the metadata-only pod-level security posture. Pointer
// fields are nil when the spec leaves them unset.
type PodSecurityContext struct {
	RunAsNonRoot *bool
	RunAsUser    *int64
	FSGroup      *int64
	HostNetwork  bool
	HostPID      bool
	HostIPC      bool
}

// ContainerSecurityContext is the metadata-only container security posture.
type ContainerSecurityContext struct {
	Privileged               *bool
	AllowPrivilegeEscalation *bool
	ReadOnlyRootFilesystem   *bool
	RunAsNonRoot             *bool
	RunAsUser                *int64
	DroppedCapabilities      []string
	AddedCapabilities        []string
}

// ServicePortSummary is one declared Service port. TargetPort is the
// IntOrString rendered as a string ("8080" or "http").
type ServicePortSummary struct {
	Name       string
	Protocol   string
	Port       int32
	TargetPort string
	NodePort   int32
}

// IngressPathSummary is one Ingress rule path and the backend it routes to.
// BackendPort is the port number or name rendered as a string.
type IngressPathSummary struct {
	Host           string
	Path           string
	PathType       string
	BackendService string
	BackendPort    string
}

// NodeObject is the metadata-only view of one Node. Instance type, zone,
// region, and nodegroup are derived from Meta.Labels at emission time.
type NodeObject struct {
	Meta           ObjectMeta
	ProviderID     string
	KubeletVersion string
	Unschedulable  bool
	Conditions     []ConditionSummary
}

// PersistentVolumeClaimObject is the metadata-only view of one claim.
type PersistentVolumeClaimObject struct {
	Meta             ObjectMeta
	StorageClass     string
	VolumeName       string
	Phase            string
	AccessModes      []string
	RequestedStorage string
	CapacityStorage  string
}

// PersistentVolumeObject is the metadata-only view of one PersistentVolume.
type PersistentVolumeObject struct {
	Meta            ObjectMeta
	StorageClass    string
	Phase           string
	ReclaimPolicy   string
	CapacityStorage string
	AccessModes     []string
	ClaimNamespace  string
	ClaimName       string
	CSIDriver       string
	CSIVolumeHandle string
}

// ConfigMapObject is the metadata-only view of one ConfigMap: data KEY names
// only. There is deliberately no field that could hold a Data or BinaryData
// value.
type ConfigMapObject struct {
	Meta           ObjectMeta
	DataKeys       []string
	BinaryDataKeys []string
	Immutable      *bool
}

// NetworkPolicyObject is the metadata-only view of one NetworkPolicy: its
// pod selector, policy types, and rule counts (not the rules themselves).
type NetworkPolicyObject struct {
	Meta             ObjectMeta
	PodSelector      map[string]string
	PolicyTypes      []string
	IngressRuleCount int32
	EgressRuleCount  int32
}

// HPAObject is the metadata-only view of one HorizontalPodAutoscaler.
type HPAObject struct {
	Meta                  ObjectMeta
	ScaleTargetKind       string
	ScaleTargetName       string
	ScaleTargetAPIVersion string
	MinReplicas           *int32
	MaxReplicas           int32
	CurrentReplicas       int32
	DesiredReplicas       int32
}

// PDBObject is the metadata-only view of one PodDisruptionBudget.
// MinAvailable and MaxUnavailable are IntOrString values rendered as strings.
type PDBObject struct {
	Meta               ObjectMeta
	Selector           map[string]string
	MinAvailable       string
	MaxUnavailable     string
	CurrentHealthy     int32
	DesiredHealthy     int32
	DisruptionsAllowed int32
	ExpectedPods       int32
}

// collectCoreObjects lists the #39 core object families and emits one fact per
// object. A forbidden or unserved family degrades to a scoped warning and a
// partial generation through markPartial, never a failed snapshot.
func (b *generationBuilder) collectCoreObjects(ctx context.Context, client Client) error {
	fc := b.factContext()
	steps := []func() error{
		func() error {
			return collectFamily(ctx, b, ResourceScopeNodes, client.ListNodes,
				func(o NodeObject) ObjectMeta { return o.Meta }, fc, NewNodeEnvelope)
		},
		func() error {
			return collectFamily(ctx, b, ResourceScopePersistentVolumes, client.ListPersistentVolumes,
				func(o PersistentVolumeObject) ObjectMeta { return o.Meta }, fc, NewPersistentVolumeEnvelope)
		},
		func() error {
			return collectFamily(ctx, b, ResourceScopePersistentVolumeClaims, client.ListPersistentVolumeClaims,
				func(o PersistentVolumeClaimObject) ObjectMeta { return o.Meta }, fc, NewPersistentVolumeClaimEnvelope)
		},
		func() error {
			return collectFamily(ctx, b, ResourceScopeConfigMaps, client.ListConfigMaps,
				func(o ConfigMapObject) ObjectMeta { return o.Meta }, fc, NewConfigMapMetadataEnvelope)
		},
		func() error {
			return collectFamily(ctx, b, ResourceScopeNetworkPolicies, client.ListNetworkPolicies,
				func(o NetworkPolicyObject) ObjectMeta { return o.Meta }, fc, NewNetworkPolicyEnvelope)
		},
		func() error {
			return collectFamily(ctx, b, ResourceScopeHorizontalPodAutoscalers, client.ListHorizontalPodAutoscalers,
				func(o HPAObject) ObjectMeta { return o.Meta }, fc, NewHPAEnvelope)
		},
		func() error {
			return collectFamily(ctx, b, ResourceScopePodDisruptionBudgets, client.ListPodDisruptionBudgets,
				func(o PDBObject) ObjectMeta { return o.Meta }, fc, NewPDBEnvelope)
		},
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// collectFamily lists one object family, records partial coverage, indexes
// each object's UID, and appends the fact build emits for it.
func collectFamily[T any](
	ctx context.Context,
	b *generationBuilder,
	resourceScope string,
	list func(context.Context) (ListResult[T], error),
	meta func(T) ObjectMeta,
	fc ObjectFactContext,
	build func(ObjectFactContext, T) (Envelope, error),
) error {
	var result ListResult[T]
	if err := b.recordListCall(ctx, resourceScope, func(ctx context.Context) error {
		var listErr error
		result, listErr = list(ctx)
		return listErr
	}); err != nil {
		return err
	}
	if err := b.markPartial(ctx, resourceScope, result.Partial, result.Reason); err != nil {
		return err
	}
	for _, item := range result.Items {
		b.indexObject(meta(item))
		envelope, err := build(fc, item)
		if err != nil {
			return err
		}
		b.append(ctx, envelope)
	}
	return nil
}

// factContext returns the snapshot boundary fields every object fact shares.
func (b *generationBuilder) factContext() ObjectFactContext {
	return ObjectFactContext{
		ClusterID:           b.target.ClusterID,
		GenerationID:        b.generationID(),
		CollectorInstanceID: b.collectorInstanceID,
		FencingToken:        b.target.FencingToken,
		ObservedAt:          b.observedAt,
		SourceURI:           b.target.SourceURI,
	}
}

// sortedUniqueStrings trims, drops blanks, sorts, and deduplicates values. It
// returns nil (never an empty slice) when nothing remains, so an absent list
// stays absent on the wire.
func sortedUniqueStrings(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, dup := seen[value]; dup {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return out
}

// optionalString returns a pointer to the trimmed value, or nil when blank.
func optionalString(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

// int32Ptr returns a pointer to a copy of value.
func int32Ptr(value int32) *int32 { return &value }
