// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
)

// Envelope builders for the #39 storage, configuration, and controller
// object families. Every builder is metadata-only: counts, names, and
// declared shape, never data values.

// NewPersistentVolumeClaimEnvelope builds the
// kubernetes_live.persistent_volume_claim fact for one claim.
func NewPersistentVolumeClaimEnvelope(fc ObjectFactContext, claim PersistentVolumeClaimObject) (Envelope, error) {
	return fc.objectEnvelope(claim.Meta, KubernetesPersistentVolumeClaimFactKind, func(base objectBase) (map[string]any, error) {
		return sdkfactschema.EncodeKubernetesLivePersistentVolumeClaim(kuberneteslivev1.PersistentVolumeClaim{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			StorageClass:       optionalString(claim.StorageClass),
			VolumeName:         optionalString(claim.VolumeName),
			Phase:              optionalString(claim.Phase),
			AccessModes:        sortedUniqueStrings(claim.AccessModes),
			RequestedStorage:   optionalString(claim.RequestedStorage),
			CapacityStorage:    optionalString(claim.CapacityStorage),
			Labels:             sortedStringMap(claim.Meta.Labels),
			CorrelationAnchors: anchors(base.objectID, claim.VolumeName),
		})
	})
}

// NewPersistentVolumeEnvelope builds the kubernetes_live.persistent_volume
// fact for one PersistentVolume.
func NewPersistentVolumeEnvelope(fc ObjectFactContext, volume PersistentVolumeObject) (Envelope, error) {
	return fc.objectEnvelope(volume.Meta, KubernetesPersistentVolumeFactKind, func(base objectBase) (map[string]any, error) {
		return sdkfactschema.EncodeKubernetesLivePersistentVolume(kuberneteslivev1.PersistentVolume{
			ObjectID: base.objectID, ClusterID: base.clusterID,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			StorageClass:       optionalString(volume.StorageClass),
			Phase:              optionalString(volume.Phase),
			ReclaimPolicy:      optionalString(volume.ReclaimPolicy),
			CapacityStorage:    optionalString(volume.CapacityStorage),
			AccessModes:        sortedUniqueStrings(volume.AccessModes),
			ClaimNamespace:     optionalString(volume.ClaimNamespace),
			ClaimName:          optionalString(volume.ClaimName),
			CSIDriver:          optionalString(volume.CSIDriver),
			CSIVolumeHandle:    optionalString(volume.CSIVolumeHandle),
			Labels:             sortedStringMap(volume.Meta.Labels),
			CorrelationAnchors: anchors(base.objectID, volume.CSIVolumeHandle),
		})
	})
}

// NewConfigMapMetadataEnvelope builds the kubernetes_live.config_map_metadata
// fact for one ConfigMap. Only data KEY names travel; ConfigMapObject has no
// field that could carry a value.
func NewConfigMapMetadataEnvelope(fc ObjectFactContext, configMap ConfigMapObject) (Envelope, error) {
	return fc.objectEnvelope(configMap.Meta, KubernetesConfigMapMetadataFactKind, func(base objectBase) (map[string]any, error) {
		return sdkfactschema.EncodeKubernetesLiveConfigMapMetadata(kuberneteslivev1.ConfigMapMetadata{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			DataKeys:           sortedUniqueStrings(configMap.DataKeys),
			BinaryDataKeys:     sortedUniqueStrings(configMap.BinaryDataKeys),
			Immutable:          configMap.Immutable,
			Labels:             sortedStringMap(configMap.Meta.Labels),
			CorrelationAnchors: anchors(base.objectID),
		})
	})
}

// NewNetworkPolicyEnvelope builds the kubernetes_live.network_policy fact for
// one NetworkPolicy.
func NewNetworkPolicyEnvelope(fc ObjectFactContext, policy NetworkPolicyObject) (Envelope, error) {
	return fc.objectEnvelope(policy.Meta, KubernetesNetworkPolicyFactKind, func(base objectBase) (map[string]any, error) {
		return sdkfactschema.EncodeKubernetesLiveNetworkPolicy(kuberneteslivev1.NetworkPolicy{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			PodSelector:        sortedStringMap(policy.PodSelector),
			PolicyTypes:        sortedUniqueStrings(policy.PolicyTypes),
			IngressRuleCount:   int32Ptr(policy.IngressRuleCount),
			EgressRuleCount:    int32Ptr(policy.EgressRuleCount),
			Labels:             sortedStringMap(policy.Meta.Labels),
			CorrelationAnchors: anchors(base.objectID),
		})
	})
}

// NewHPAEnvelope builds the kubernetes_live.hpa fact for one
// HorizontalPodAutoscaler.
func NewHPAEnvelope(fc ObjectFactContext, hpa HPAObject) (Envelope, error) {
	return fc.objectEnvelope(hpa.Meta, KubernetesHPAFactKind, func(base objectBase) (map[string]any, error) {
		return sdkfactschema.EncodeKubernetesLiveHPA(kuberneteslivev1.HPA{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			ScaleTargetKind:       optionalString(hpa.ScaleTargetKind),
			ScaleTargetName:       optionalString(hpa.ScaleTargetName),
			ScaleTargetAPIVersion: optionalString(hpa.ScaleTargetAPIVersion),
			MinReplicas:           hpa.MinReplicas,
			MaxReplicas:           int32Ptr(hpa.MaxReplicas),
			CurrentReplicas:       int32Ptr(hpa.CurrentReplicas),
			DesiredReplicas:       int32Ptr(hpa.DesiredReplicas),
			Labels:                sortedStringMap(hpa.Meta.Labels),
			CorrelationAnchors:    anchors(base.objectID),
		})
	})
}

// NewPDBEnvelope builds the kubernetes_live.pdb fact for one
// PodDisruptionBudget.
func NewPDBEnvelope(fc ObjectFactContext, pdb PDBObject) (Envelope, error) {
	return fc.objectEnvelope(pdb.Meta, KubernetesPDBFactKind, func(base objectBase) (map[string]any, error) {
		return sdkfactschema.EncodeKubernetesLivePDB(kuberneteslivev1.PDB{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			Selector:           sortedStringMap(pdb.Selector),
			MinAvailable:       optionalString(pdb.MinAvailable),
			MaxUnavailable:     optionalString(pdb.MaxUnavailable),
			CurrentHealthy:     int32Ptr(pdb.CurrentHealthy),
			DesiredHealthy:     int32Ptr(pdb.DesiredHealthy),
			DisruptionsAllowed: int32Ptr(pdb.DisruptionsAllowed),
			ExpectedPods:       int32Ptr(pdb.ExpectedPods),
			Labels:             sortedStringMap(pdb.Meta.Labels),
			CorrelationAnchors: anchors(base.objectID),
		})
	})
}
