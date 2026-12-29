// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

const (
	// ComponentID is the manifest identity of this collector. Keep it in sync
	// with metadata.id in manifest.yaml.
	ComponentID = "dev.eshu.collector.kubernetes-live"
	// CollectorKind is the durable collector family name for facts and scopes
	// emitted by the Kubernetes live collector.
	CollectorKind = kuberneteslive.CollectorKind
	// SourceSystem is the source system name facts carry when the claim does
	// not name one. Hosted claims carry the activation's source system.
	SourceSystem = kuberneteslive.CollectorKind
	// MetricsPrefix is the component-owned metric prefix declared in
	// manifest.yaml and carried by every OTEL metric emitted in
	// Result.Telemetry.
	MetricsPrefix = "eshu_dp_kubernetes_live_"
)

// Schema versions mirror the emission core (kinds.go); the manifest and the
// contract below must agree with them.
const (
	// SchemaVersionPodTemplate is the schema version of every
	// kubernetes_live.pod_template fact.
	SchemaVersionPodTemplate = kuberneteslive.KubernetesPodTemplateSchemaVersion
	// SchemaVersionV1 is the schema version of every other fact kind this
	// collector emits.
	SchemaVersionV1 = kuberneteslive.KubernetesRelationshipSchemaVersion
)

// Fact kind aliases. They are core-owned: the host requires a producer grant
// for each before accepting them from this component.
const (
	// FactKindPodTemplate identifies one pod-template observation fact.
	FactKindPodTemplate = kuberneteslive.KubernetesPodTemplateFactKind
	// FactKindRelationship identifies one directed object-edge fact.
	FactKindRelationship = kuberneteslive.KubernetesRelationshipFactKind
	// FactKindWarning identifies one non-fatal collection warning fact.
	FactKindWarning = kuberneteslive.KubernetesWarningFactKind
	// FactKindNamespace identifies one namespace observation fact.
	FactKindNamespace = kuberneteslive.KubernetesNamespaceFactKind

	// FactKindService identifies one Service object fact.
	FactKindService = kuberneteslive.KubernetesServiceFactKind
	// FactKindIngress identifies one Ingress object fact.
	FactKindIngress = kuberneteslive.KubernetesIngressFactKind
	// FactKindNode identifies one Node object fact.
	FactKindNode = kuberneteslive.KubernetesNodeFactKind
	// FactKindPersistentVolumeClaim identifies one PersistentVolumeClaim fact.
	FactKindPersistentVolumeClaim = kuberneteslive.KubernetesPersistentVolumeClaimFactKind
	// FactKindPersistentVolume identifies one PersistentVolume fact.
	FactKindPersistentVolume = kuberneteslive.KubernetesPersistentVolumeFactKind
	// FactKindConfigMapMetadata identifies one ConfigMap metadata fact (data
	// key names only).
	FactKindConfigMapMetadata = kuberneteslive.KubernetesConfigMapMetadataFactKind
	// FactKindSecretMetadata identifies one Secret metadata fact, inferred
	// from references; never Secret values.
	FactKindSecretMetadata = kuberneteslive.KubernetesSecretMetadataFactKind
	// FactKindNetworkPolicy identifies one NetworkPolicy fact.
	FactKindNetworkPolicy = kuberneteslive.KubernetesNetworkPolicyFactKind
	// FactKindHPA identifies one HorizontalPodAutoscaler fact.
	FactKindHPA = kuberneteslive.KubernetesHPAFactKind
	// FactKindPDB identifies one PodDisruptionBudget fact.
	FactKindPDB = kuberneteslive.KubernetesPDBFactKind

	// FactKindExternalSecret identifies one ExternalSecret or
	// SecretProviderClass binding fact: remote key references and target
	// Secret names, never values.
	FactKindExternalSecret = kuberneteslive.KubernetesExternalSecretFactKind
	// FactKindGatewayRoute identifies one Gateway API route fact.
	FactKindGatewayRoute = kuberneteslive.KubernetesGatewayRouteFactKind
	// FactKindGitOpsApplication identifies one Argo CD or Flux application
	// fact, with credential-free repository URLs.
	FactKindGitOpsApplication = kuberneteslive.KubernetesGitOpsApplicationFactKind
	// FactKindPlatformResource identifies one Argo CD, Crossplane,
	// Karpenter, or Grafana Operator platform custom resource fact: metadata,
	// conditions (type, status, reason), and a typed summary, never a spec
	// blob, Secret value, or dashboard JSON.
	FactKindPlatformResource = kuberneteslive.KubernetesPlatformResourceFactKind

	// FactKindServiceAccount identifies one Kubernetes ServiceAccount fact.
	FactKindServiceAccount = kuberneteslive.KubernetesServiceAccountFactKind
	// FactKindRBACRole identifies one RBAC role fact.
	FactKindRBACRole = kuberneteslive.KubernetesRBACRoleFactKind
	// FactKindRBACBinding identifies one RBAC binding fact.
	FactKindRBACBinding = kuberneteslive.KubernetesRBACBindingFactKind
	// FactKindWorkloadIdentityUse identifies one workload identity use fact.
	FactKindWorkloadIdentityUse = kuberneteslive.KubernetesWorkloadIdentityUseFactKind
	// FactKindGCPWorkloadIdentityBinding identifies one GCP workload identity
	// binding fact.
	FactKindGCPWorkloadIdentityBinding = kuberneteslive.KubernetesGCPWorkloadIdentityBindingFactKind
	// FactKindServiceAccountTokenPosture identifies one ServiceAccount token
	// posture fact.
	FactKindServiceAccountTokenPosture = kuberneteslive.KubernetesServiceAccountTokenPostureFactKind
	// FactKindEKSIRSAAnnotation identifies one EKS IRSA annotation fact.
	FactKindEKSIRSAAnnotation = kuberneteslive.EKSIRSAAnnotationFactKind
	// FactKindEKSPodIdentityAssociation identifies one EKS pod identity
	// association fact.
	FactKindEKSPodIdentityAssociation = kuberneteslive.EKSPodIdentityAssociationFactKind
	// FactKindSecretsIAMCoverageWarning identifies one secrets/IAM coverage
	// warning fact.
	FactKindSecretsIAMCoverageWarning = kuberneteslive.SecretsIAMCoverageWarningFactKind
)

// FactKinds returns every fact kind this collector may emit, in the order the
// manifest declares them.
func FactKinds() []string {
	return []string{
		FactKindPodTemplate,
		FactKindRelationship,
		FactKindWarning,
		FactKindNamespace,
		FactKindService,
		FactKindIngress,
		FactKindNode,
		FactKindPersistentVolumeClaim,
		FactKindPersistentVolume,
		FactKindConfigMapMetadata,
		FactKindSecretMetadata,
		FactKindNetworkPolicy,
		FactKindHPA,
		FactKindPDB,
		FactKindExternalSecret,
		FactKindGatewayRoute,
		FactKindGitOpsApplication,
		FactKindPlatformResource,
		FactKindServiceAccount,
		FactKindRBACRole,
		FactKindRBACBinding,
		FactKindWorkloadIdentityUse,
		FactKindGCPWorkloadIdentityBinding,
		FactKindServiceAccountTokenPosture,
		FactKindEKSIRSAAnnotation,
		FactKindEKSPodIdentityAssociation,
		FactKindSecretsIAMCoverageWarning,
	}
}

// schemaVersionFor returns the schema version of one emitted fact kind.
func schemaVersionFor(kind string) string {
	if kind == FactKindPodTemplate {
		return SchemaVersionPodTemplate
	}
	return SchemaVersionV1
}

// Contract returns the SDK fact families this collector may emit.
func Contract() sdk.Contract {
	kinds := FactKinds()
	facts := make([]sdk.FactDeclaration, 0, len(kinds))
	for _, kind := range kinds {
		facts = append(facts, sdk.FactDeclaration{
			Kind:             kind,
			SchemaVersions:   []string{schemaVersionFor(kind)},
			SourceConfidence: []sdk.SourceConfidence{sdk.SourceConfidenceReported},
		})
	}
	return sdk.Contract{ProtocolVersion: sdk.ProtocolVersionV1Alpha1, Facts: facts}
}
