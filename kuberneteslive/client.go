// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import "context"

// Provenance: ported verbatim from
// go/internal/collector/kuberneteslive/client.go at core commit 95dfc56ebb54.
// These backend-neutral, metadata-only views are the seam between the
// collector source and the Kubernetes API adapter; the adapter lives outside
// this proof (live-backend cutover) while test fakes implement Client here.

// ObjectMeta is the backend-neutral, metadata-only view of one Kubernetes
// object. It deliberately excludes any spec field that could carry secret
// values, ConfigMap data payloads, or environment variable values. The
// client-go adapter is responsible for mapping typed objects into this shape
// and must not populate sensitive fields.
type ObjectMeta struct {
	APIGroup        string
	Version         string
	Resource        string
	Namespace       string
	Name            string
	UID             string
	ResourceVersion string
	Labels          map[string]string
	// Annotations are the object's identity-binding annotations ONLY, not the
	// full Kubernetes ObjectMeta.Annotations map. The client-go adapter
	// allowlist-filters at capture time to a fixed, small key set; annotation
	// values are otherwise unbounded and can embed secret material, so nothing
	// outside the allowlist may reach this field.
	Annotations     map[string]string
	OwnerReferences []OwnerReference
}

// OwnerReference is one owner edge declared on an object's metadata.
type OwnerReference struct {
	APIVersion string
	Kind       string
	Name       string
	UID        string
}

// WorkloadObject is the metadata-only view of a pod-template-backed workload.
// Containers carry image refs and env var names only.
type WorkloadObject struct {
	Meta                         ObjectMeta
	ServiceAccount               string
	ProjectedServiceAccountToken bool
	Selector                     map[string]string
	Containers                   []ContainerSummary
	// DesiredReplicas is the DESIRED replica count, or a DaemonSet's OBSERVED
	// .Status.DesiredNumberScheduled. Nil for a Pod, Job, or CronJob object.
	DesiredReplicas *int32
	// ReadyReplicas is the OBSERVED ready replica count. Nil for a Pod, Job,
	// or CronJob object.
	ReadyReplicas *int32
	// AvailableReplicas is the OBSERVED available replica count. Nil for a
	// Pod, Job, or CronJob object.
	AvailableReplicas *int32
	// PodPhase is the OBSERVED pod lifecycle phase. Nil for every other
	// workload kind.
	PodPhase *string
	// NodeName is the node a Pod is scheduled on (pod.Spec.NodeName). Empty
	// for every other workload kind and for an unscheduled Pod.
	NodeName string
	// SecretRefs are the NAMES of Secrets the pod spec references (env
	// secretKeyRef, envFrom secretRef, secret volumes, imagePullSecrets).
	// Names only: Secret contents are never read.
	SecretRefs []string
	// ConfigMapRefs are the NAMES of ConfigMaps the pod spec references (env
	// configMapKeyRef, envFrom configMapRef, configMap volumes).
	ConfigMapRefs []string
	// PVCRefs are the claim names of persistentVolumeClaim volumes.
	PVCRefs []string
	// SecurityContext is the metadata-only pod security posture, or nil when
	// the spec declares none.
	SecurityContext *PodSecurityContext
	// RestartCount is the OBSERVED sum of a Pod's regular container restart
	// counts. Nil for every other workload kind.
	RestartCount *int32
	// Conditions are the OBSERVED pod conditions (type, status, reason only;
	// the free-text message is never collected). Nil for non-Pod kinds.
	Conditions []ConditionSummary
}

// ServiceObject is the metadata-only view of a Service.
type ServiceObject struct {
	Meta         ObjectMeta
	Selector     map[string]string
	Type         string
	ClusterIP    string
	ExternalName string
	Ports        []ServicePortSummary
	// LoadBalancerIngresses are status.loadBalancer.ingress[] hostnames or IPs.
	LoadBalancerIngresses []string
	// Annotations are restricted to FilterServiceAnnotations at capture time.
	Annotations map[string]string
}

// IngressObject is the metadata-only view of an Ingress and the service names
// it routes to within its namespace.
type IngressObject struct {
	Meta            ObjectMeta
	BackendServices []string
	// IngressClass is spec.ingressClassName, else the kubernetes.io/ingress.class
	// annotation.
	IngressClass string
	// Hostnames are the rule and TLS hosts.
	Hostnames []string
	Paths     []IngressPathSummary
	// LoadBalancerIngresses are status.loadBalancer.ingress[] hostnames or IPs.
	LoadBalancerIngresses []string
	// TLSSecretNames are spec.tls[].secretName values: Secret NAMES only.
	TLSSecretNames []string
	// Annotations are restricted to FilterIngressAnnotations at capture time.
	Annotations map[string]string
}

// ServiceAccountObject is the metadata-only view of one Kubernetes
// ServiceAccount. It carries annotation keys and bounded reference counts, not
// token, Secret, or image-pull-secret names or values.
type ServiceAccountObject struct {
	Meta           ObjectMeta
	AnnotationKeys []string
	IRSAAnnotation string
	// GCPServiceAccountAnnotation is the iam.gke.io/gcp-service-account
	// annotation value when present. The source hashes it before fact emission.
	GCPServiceAccountAnnotation string
	AutomountToken              *bool
	SecretRefCount              int
	ImagePullSecretRefCount     int
}

// RBACRuleSummary is the metadata-only view of a Kubernetes RBAC policy rule.
// ResourceNames and non-resource URLs are sensitive selectors, so the collector
// keeps only presence and counts for those fields.
type RBACRuleSummary struct {
	Verbs                  []string
	APIGroups              []string
	Resources              []string
	ResourceNameCount      int
	ResourceNamesPresent   bool
	NonResourceURLCount    int
	NonResourceURLsPresent bool
}

const (
	// RBACRoleKindRole identifies a namespace-scoped Kubernetes Role.
	RBACRoleKindRole = "Role"
	// RBACRoleKindClusterRole identifies a cluster-scoped Kubernetes
	// ClusterRole.
	RBACRoleKindClusterRole = "ClusterRole"
	// BindingKindRoleBinding identifies a namespace-scoped RoleBinding.
	BindingKindRoleBinding = "RoleBinding"
	// BindingKindClusterRoleBinding identifies a cluster-wide
	// ClusterRoleBinding.
	BindingKindClusterRoleBinding = "ClusterRoleBinding"
	// BindingScopeNamespace identifies namespaced binding evidence.
	BindingScopeNamespace = "namespace"
	// BindingScopeCluster identifies cluster-wide binding evidence.
	BindingScopeCluster = "cluster"
)

// RBACRoleObject is the metadata-only view of a Role or ClusterRole.
type RBACRoleObject struct {
	Meta  ObjectMeta
	Kind  string
	Rules []RBACRuleSummary
}

// RBACSubject is a role binding subject. The collector source accepts raw names
// only long enough to build deterministic redacted join keys.
type RBACSubject struct {
	Kind      string
	APIGroup  string
	Namespace string
	Name      string
}

// RBACBindingObject is the metadata-only view of a RoleBinding or
// ClusterRoleBinding.
type RBACBindingObject struct {
	Meta            ObjectMeta
	Kind            string
	RoleRefKind     string
	RoleRefAPIGroup string
	RoleRefName     string
	Subjects        []RBACSubject
}

// ListResult carries listed objects and a Partial flag. Partial is true when
// the underlying API returned an error after some pages or forbade the list, so
// the snapshot for that resource family is incomplete.
type ListResult[T any] struct {
	Items   []T
	Partial bool
	// Reason is set to a Warning* code when Partial is true.
	Reason string
}

// Client is the narrow, read-only Kubernetes API surface used by the collector.
// It is implemented by the client-go adapter and by test fakes. Every method is
// a read-only list; the interface intentionally exposes no create, update,
// patch, delete, exec, attach, portforward, log, or Secret method of any kind:
// Secret metadata is inferred from references (see SecretMetadataProvider).
type Client interface {
	// PingReadOnly verifies read access without mutating the cluster.
	PingReadOnly(context.Context) error
	ListNamespaces(context.Context) (ListResult[ObjectMeta], error)
	ListPods(context.Context) (ListResult[WorkloadObject], error)
	ListDeployments(context.Context) (ListResult[WorkloadObject], error)
	ListReplicaSets(context.Context) (ListResult[WorkloadObject], error)
	ListStatefulSets(context.Context) (ListResult[WorkloadObject], error)
	ListDaemonSets(context.Context) (ListResult[WorkloadObject], error)
	ListJobs(context.Context) (ListResult[WorkloadObject], error)
	ListCronJobs(context.Context) (ListResult[WorkloadObject], error)
	ListServices(context.Context) (ListResult[ServiceObject], error)
	ListIngresses(context.Context) (ListResult[IngressObject], error)
	ListServiceAccounts(context.Context) (ListResult[ServiceAccountObject], error)
	ListRoles(context.Context) (ListResult[RBACRoleObject], error)
	ListClusterRoles(context.Context) (ListResult[RBACRoleObject], error)
	ListRoleBindings(context.Context) (ListResult[RBACBindingObject], error)
	ListClusterRoleBindings(context.Context) (ListResult[RBACBindingObject], error)
	ListNodes(context.Context) (ListResult[NodeObject], error)
	ListPersistentVolumeClaims(context.Context) (ListResult[PersistentVolumeClaimObject], error)
	ListPersistentVolumes(context.Context) (ListResult[PersistentVolumeObject], error)
	// ListConfigMaps returns ConfigMap metadata and data KEY names only; an
	// implementation must never copy Data or BinaryData values.
	ListConfigMaps(context.Context) (ListResult[ConfigMapObject], error)
	ListNetworkPolicies(context.Context) (ListResult[NetworkPolicyObject], error)
	ListHorizontalPodAutoscalers(context.Context) (ListResult[HPAObject], error)
	ListPodDisruptionBudgets(context.Context) (ListResult[PDBObject], error)
	// ListOptionalResources discovers which optional CRD families the cluster
	// serves (External Secrets, Secrets Store CSI, Gateway API, Argo CD, Flux)
	// and lists only those. An unserved family is absent from the result with
	// no gap; a forbidden or undiscoverable one is reported in Gaps. See
	// OptionalResources (optional_crds.go).
	ListOptionalResources(context.Context) (OptionalResources, error)
}

// ClientFactory creates a read-only client for one configured cluster target.
// Auth (kubeconfig file or in-cluster service account) lives behind this seam,
// keeping the collector source free of client-go imports.
type ClientFactory interface {
	Client(context.Context, ClusterTarget) (Client, error)
}

// ClientFactoryFunc adapts a function into a ClientFactory.
type ClientFactoryFunc func(context.Context, ClusterTarget) (Client, error)

// Client creates a read-only client for the target.
func (f ClientFactoryFunc) Client(ctx context.Context, target ClusterTarget) (Client, error) {
	return f(ctx, target)
}
