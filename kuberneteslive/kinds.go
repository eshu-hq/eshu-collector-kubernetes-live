// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

// Provenance: kind and schema-version constants ported from
// go/internal/facts/cloud/kubernetes_live.go and
// go/internal/facts/identity/iam.go at core commit 95dfc56ebb54. Values are
// pinned byte-exact by the parity proof test against the checked-in fixture
// pack; do not change them without a contract migration. pod_template moved
// to 1.4.0 in #39: an additive minor bump (every new field is optional).

// Kubernetes live fact kinds and schema versions.
const (
	KubernetesPodTemplateFactKind  = "kubernetes_live.pod_template"
	KubernetesRelationshipFactKind = "kubernetes_live.relationship"
	KubernetesWarningFactKind      = "kubernetes_live.warning"
	KubernetesNamespaceFactKind    = "kubernetes_live.namespace"

	KubernetesPodTemplateSchemaVersion  = "1.4.0"
	KubernetesRelationshipSchemaVersion = "1.0.0"
	KubernetesWarningSchemaVersion      = "1.0.0"
	KubernetesNamespaceSchemaVersion    = "1.0.0"
)

// KubernetesLiveFactKinds lists every kubernetes_live.* kind this collector
// emits: the four in-tree kinds, then KubernetesObjectFactKinds.
func KubernetesLiveFactKinds() []string {
	return append([]string{
		KubernetesPodTemplateFactKind,
		KubernetesRelationshipFactKind,
		KubernetesWarningFactKind,
		KubernetesNamespaceFactKind,
	}, KubernetesObjectFactKinds()...)
}

// KubernetesObjectFactKinds lists the ten object kinds added by #39
// (envelope_objects.go) followed by the optional-CRD kinds added by #40 and
// #48 (KubernetesOptionalCRDFactKinds), all at KubernetesObjectSchemaVersion.
func KubernetesObjectFactKinds() []string {
	return append(kubernetesCoreObjectFactKinds(), KubernetesOptionalCRDFactKinds()...)
}

// KubernetesOptionalCRDFactKinds lists the kinds built from optional CRDs
// (optional_crds.go): ExternalSecret and SecretProviderClass bindings,
// Gateway API routes, Argo CD / Flux applications, and the platform
// controller resources of #48 (platform_resources.go).
func KubernetesOptionalCRDFactKinds() []string {
	return []string{
		KubernetesExternalSecretFactKind,
		KubernetesGatewayRouteFactKind,
		KubernetesGitOpsApplicationFactKind,
		KubernetesPlatformResourceFactKind,
	}
}

// kubernetesCoreObjectFactKinds lists the ten #39 object kinds.
func kubernetesCoreObjectFactKinds() []string {
	return []string{
		KubernetesServiceFactKind,
		KubernetesIngressFactKind,
		KubernetesNodeFactKind,
		KubernetesPersistentVolumeClaimFactKind,
		KubernetesPersistentVolumeFactKind,
		KubernetesConfigMapMetadataFactKind,
		KubernetesSecretMetadataFactKind,
		KubernetesNetworkPolicyFactKind,
		KubernetesHPAFactKind,
		KubernetesPDBFactKind,
	}
}

// Secrets/IAM posture fact kinds and schema version carried by this collector.
const (
	KubernetesServiceAccountFactKind             = "k8s_service_account"
	KubernetesRBACRoleFactKind                   = "k8s_rbac_role"
	KubernetesRBACBindingFactKind                = "k8s_rbac_binding"
	KubernetesWorkloadIdentityUseFactKind        = "k8s_workload_identity_use"
	KubernetesGCPWorkloadIdentityBindingFactKind = "k8s_gcp_workload_identity_binding" // #nosec G101 -- fact-kind schema identifier, not a credential
	KubernetesServiceAccountTokenPostureFactKind = "k8s_service_account_token_posture" // #nosec G101 -- fact-kind schema identifier, not a credential
	EKSIRSAAnnotationFactKind                    = "eks_irsa_annotation"
	EKSPodIdentityAssociationFactKind            = "eks_pod_identity_association"
	SecretsIAMCoverageWarningFactKind            = "secrets_iam_coverage_warning"

	SecretsIAMSchemaVersionV1 = "1.0.0"
)
