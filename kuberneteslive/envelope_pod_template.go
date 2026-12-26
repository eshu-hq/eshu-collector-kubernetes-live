// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"fmt"
	"sort"
	"strings"
	"time"

	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
)

// Provenance: ContainerSummary, PodTemplateObservation, NewPodTemplateEnvelope,
// and typedContainer moved here from envelope.go (ported from
// go/internal/collector/kuberneteslive/envelope.go at core commit
// 95dfc56ebb54) so the schema 1.4.0 enrichment (#39) fits the file-size cap.
// Every 1.4.0 field is nil when absent, so a 1.3.0-shaped observation encodes
// to byte-identical payload JSON.

// ContainerSummary is the redacted, metadata-only view of one container or
// init container. It carries image references and declared shape, never
// environment values, secret references resolved to values, or logs.
type ContainerSummary struct {
	Name string
	// Image is the raw image reference string as declared in the pod template.
	Image string
	// Init reports whether this is an init container.
	Init bool
	// Ports are declared container ports.
	Ports []int32
	// EnvKeys are environment variable NAMES only. Values are never collected.
	EnvKeys []string
	// EnvFromSecret reports whether the container references secret-backed env
	// without collecting any value. It records the existence of a reference for
	// drift evidence only.
	EnvFromSecret bool
	// ResolvedImageDigest is the CRI-resolved digest for this container,
	// normalized from pod.Status.ContainerStatuses[].ImageID into the bare
	// repo@sha256:<digest> form. It is empty when the pod status has not been
	// observed (e.g. for Deployments and ReplicaSets, which carry pod spec only)
	// or when the ImageID cannot be normalized to a repo@sha256:<digest> form.
	// It is metadata-only — a digest is a content fingerprint, never a secret.
	ResolvedImageDigest string
	// CPURequest, CPULimit, MemoryRequest, and MemoryLimit are canonical
	// Kubernetes quantity strings ("250m", "512Mi"); empty when undeclared.
	CPURequest    string
	CPULimit      string
	MemoryRequest string
	MemoryLimit   string
	// SecurityContext is the metadata-only container security posture, or nil
	// when the container declares none.
	SecurityContext *ContainerSecurityContext
	// RestartCount is the OBSERVED restart count from the Pod's container
	// status. Nil for pod templates and for a container with no status yet.
	RestartCount *int32
}

// PodTemplateObservation is the input for one kubernetes_live.pod_template fact.
type PodTemplateObservation struct {
	Identity       ObjectIdentity
	Containers     []ContainerSummary
	ServiceAccount string
	Selector       map[string]string
	Labels         map[string]string
	// Annotations are the workload's declared annotations, carried through to
	// the emitted fact's optional Annotations field. It exists to surface the
	// ArgoCD argocd.argoproj.io/tracking-id annotation, the declared->live
	// identity signal #5471 F2 introduces. Nil when the source object had no
	// annotations or none were observed.
	Annotations         map[string]string
	GenerationID        string
	CollectorInstanceID string
	FencingToken        int64
	ObservedAt          time.Time
	SourceURI           string
	// DesiredReplicas is the DESIRED replica count from a Deployment,
	// ReplicaSet, or StatefulSet's .Spec.Replicas, or a DaemonSet's OBSERVED
	// .Status.DesiredNumberScheduled (a DaemonSet has no replica spec; its
	// per-node scheduling count is the closest analogue). Nil for a Pod, Job,
	// or CronJob observation.
	DesiredReplicas *int32
	// ReadyReplicas is the OBSERVED ready replica count from a Deployment,
	// ReplicaSet, or StatefulSet's .Status.ReadyReplicas, or a DaemonSet's
	// .Status.NumberReady. Nil for a Pod, Job, or CronJob observation.
	ReadyReplicas *int32
	// AvailableReplicas is the OBSERVED available replica count from a
	// Deployment, ReplicaSet, or StatefulSet's .Status.AvailableReplicas, or a
	// DaemonSet's .Status.NumberAvailable. Nil for a Pod, Job, or CronJob
	// observation.
	AvailableReplicas *int32
	// PodPhase is the OBSERVED pod lifecycle phase from a Pod's
	// .Status.Phase. Nil for every other workload kind (Deployment,
	// ReplicaSet, StatefulSet, DaemonSet, Job, CronJob observation).
	PodPhase *string
	// NodeName, SecretRefs, ConfigMapRefs, PVCRefs, SecurityContext,
	// RestartCount, and Conditions are the schema 1.4.0 fields; see
	// WorkloadObject for their sources. Secret and ConfigMap refs are names
	// only.
	NodeName        string
	SecretRefs      []string
	ConfigMapRefs   []string
	PVCRefs         []string
	SecurityContext *PodSecurityContext
	RestartCount    *int32
	Conditions      []ConditionSummary
}

// NewPodTemplateEnvelope builds the durable pod-template fact. It redacts
// everything except metadata-only fields: image refs, env var names, declared
// ports, service account, selector/label metadata, and the 1.4.0 reference
// names, resource quantities, and security posture.
func NewPodTemplateEnvelope(observation PodTemplateObservation) (Envelope, error) {
	if err := observation.Identity.Validate(); err != nil {
		return Envelope{}, fmt.Errorf("pod template identity: %w", err)
	}
	if err := validateBoundary(observation.GenerationID, observation.CollectorInstanceID, "pod template observation"); err != nil {
		return Envelope{}, err
	}
	objectID := observation.Identity.ObjectID()
	containers := make([]kuberneteslivev1.PodTemplateContainer, 0, len(observation.Containers))
	images := make([]string, 0, len(observation.Containers))
	for _, container := range observation.Containers {
		containers = append(containers, typedContainer(container))
		if image := strings.TrimSpace(container.Image); image != "" {
			images = append(images, image)
		}
	}
	anchors := []string{objectID}
	anchors = append(anchors, images...)
	clusterID := observation.Identity.ClusterID
	groupVersionResource := observation.Identity.GroupVersionResource()
	namespace := observation.Identity.Namespace
	name := observation.Identity.Name
	uid := observation.Identity.UID
	serviceAccount := strings.TrimSpace(observation.ServiceAccount)
	payload, err := sdkfactschema.EncodeKubernetesLivePodTemplate(kuberneteslivev1.PodTemplate{
		ObjectID:             objectID,
		ClusterID:            &clusterID,
		Namespace:            &namespace,
		Name:                 &name,
		WorkloadUID:          &uid,
		GroupVersionResource: &groupVersionResource,
		ServiceAccount:       &serviceAccount,
		Containers:           containers,
		ImageRefs:            images,
		Selector:             sortedStringMap(observation.Selector),
		Labels:               sortedStringMap(observation.Labels),
		Annotations:          sortedStringMap(observation.Annotations),
		CorrelationAnchors:   anchors,
		DesiredReplicas:      observation.DesiredReplicas,
		ReadyReplicas:        observation.ReadyReplicas,
		AvailableReplicas:    observation.AvailableReplicas,
		PodPhase:             observation.PodPhase,
		NodeName:             optionalString(observation.NodeName),
		SecretRefs:           sortedUniqueStrings(observation.SecretRefs),
		ConfigMapRefs:        sortedUniqueStrings(observation.ConfigMapRefs),
		PVCRefs:              sortedUniqueStrings(observation.PVCRefs),
		SecurityContext:      podSecurityContext(observation.SecurityContext),
		RestartCount:         observation.RestartCount,
		Conditions:           conditionSummaries(observation.Conditions),
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode kubernetes_live.pod_template payload: %w", err)
	}
	payload["collector_instance_id"] = observation.CollectorInstanceID
	return newEnvelope(
		observation.Identity.ClusterID,
		KubernetesPodTemplateFactKind,
		KubernetesPodTemplateSchemaVersion,
		objectID,
		observation.GenerationID,
		observation.CollectorInstanceID,
		observation.FencingToken,
		observation.ObservedAt,
		observation.SourceURI,
		objectID,
		payload,
	)
}

func typedContainer(container ContainerSummary) kuberneteslivev1.PodTemplateContainer {
	ports := make([]int32, 0, len(container.Ports))
	ports = append(ports, container.Ports...)
	sort.Slice(ports, func(i, j int) bool { return ports[i] < ports[j] })
	envKeys := append([]string(nil), container.EnvKeys...)
	sort.Strings(envKeys)
	name := strings.TrimSpace(container.Name)
	image := strings.TrimSpace(container.Image)
	init := container.Init
	envFromSecret := container.EnvFromSecret
	pc := kuberneteslivev1.PodTemplateContainer{
		Name:            &name,
		Image:           &image,
		Init:            &init,
		Ports:           ports,
		EnvKeys:         envKeys,
		EnvFromSecret:   &envFromSecret,
		CPURequest:      optionalString(container.CPURequest),
		CPULimit:        optionalString(container.CPULimit),
		MemoryRequest:   optionalString(container.MemoryRequest),
		MemoryLimit:     optionalString(container.MemoryLimit),
		SecurityContext: containerSecurityContext(container.SecurityContext),
		RestartCount:    container.RestartCount,
	}
	if digest := strings.TrimSpace(container.ResolvedImageDigest); digest != "" {
		resolvedImageDigest := new(string)
		*resolvedImageDigest = digest
		pc.ResolvedImageDigest = resolvedImageDigest
	}
	return pc
}

// podSecurityContext maps the pod posture; nil stays nil.
func podSecurityContext(sc *PodSecurityContext) *kuberneteslivev1.PodSecurityContextSummary {
	if sc == nil {
		return nil
	}
	hostNetwork, hostPID, hostIPC := sc.HostNetwork, sc.HostPID, sc.HostIPC
	return &kuberneteslivev1.PodSecurityContextSummary{
		RunAsNonRoot: sc.RunAsNonRoot,
		RunAsUser:    sc.RunAsUser,
		FSGroup:      sc.FSGroup,
		HostNetwork:  &hostNetwork,
		HostPID:      &hostPID,
		HostIPC:      &hostIPC,
	}
}

// containerSecurityContext maps the container posture; nil stays nil.
func containerSecurityContext(sc *ContainerSecurityContext) *kuberneteslivev1.ContainerSecurityContextSummary {
	if sc == nil {
		return nil
	}
	return &kuberneteslivev1.ContainerSecurityContextSummary{
		Privileged:               sc.Privileged,
		AllowPrivilegeEscalation: sc.AllowPrivilegeEscalation,
		ReadOnlyRootFilesystem:   sc.ReadOnlyRootFilesystem,
		RunAsNonRoot:             sc.RunAsNonRoot,
		RunAsUser:                sc.RunAsUser,
		DroppedCapabilities:      sortedUniqueStrings(sc.DroppedCapabilities),
		AddedCapabilities:        sortedUniqueStrings(sc.AddedCapabilities),
	}
}
