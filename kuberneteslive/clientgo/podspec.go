// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	corev1 "k8s.io/api/core/v1"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// Pod-spec enrichment for kubernetes_live.pod_template schema 1.4.0 (#39).
// Every helper reads NAMES, declared quantities, and posture flags only: no
// env value, no Secret or ConfigMap content, and no condition message.

// podSpecRefs returns the Secret, ConfigMap, and PVC names a pod spec
// references through init, regular, and ephemeral container env and envFrom,
// direct and projected volumes, and image pull secrets. Duplicates are left
// for the emission layer to sort and dedupe.
func podSpecRefs(spec *corev1.PodSpec) (secrets, configMaps, pvcs []string) {
	r := &refCollector{}
	for i := range spec.InitContainers {
		r.addEnv(spec.InitContainers[i].Env, spec.InitContainers[i].EnvFrom)
	}
	for i := range spec.Containers {
		r.addEnv(spec.Containers[i].Env, spec.Containers[i].EnvFrom)
	}
	for i := range spec.EphemeralContainers {
		common := &spec.EphemeralContainers[i].EphemeralContainerCommon
		r.addEnv(common.Env, common.EnvFrom)
	}
	for i := range spec.Volumes {
		r.addVolume(&spec.Volumes[i])
	}
	for _, pull := range spec.ImagePullSecrets {
		r.secrets = append(r.secrets, pull.Name)
	}
	return r.secrets, r.configMaps, r.pvcs
}

// refCollector accumulates referenced object names in discovery order.
type refCollector struct {
	secrets, configMaps, pvcs []string
}

func (r *refCollector) addEnv(env []corev1.EnvVar, envFrom []corev1.EnvFromSource) {
	for _, entry := range env {
		if entry.ValueFrom == nil {
			continue
		}
		if ref := entry.ValueFrom.SecretKeyRef; ref != nil {
			r.secrets = append(r.secrets, ref.Name)
		}
		if ref := entry.ValueFrom.ConfigMapKeyRef; ref != nil {
			r.configMaps = append(r.configMaps, ref.Name)
		}
	}
	for _, source := range envFrom {
		if source.SecretRef != nil {
			r.secrets = append(r.secrets, source.SecretRef.Name)
		}
		if source.ConfigMapRef != nil {
			r.configMaps = append(r.configMaps, source.ConfigMapRef.Name)
		}
	}
}

func (r *refCollector) addVolume(volume *corev1.Volume) {
	if volume.Secret != nil {
		r.secrets = append(r.secrets, volume.Secret.SecretName)
	}
	if volume.ConfigMap != nil {
		r.configMaps = append(r.configMaps, volume.ConfigMap.Name)
	}
	if volume.PersistentVolumeClaim != nil {
		r.pvcs = append(r.pvcs, volume.PersistentVolumeClaim.ClaimName)
	}
	if volume.Projected == nil {
		return
	}
	for _, source := range volume.Projected.Sources {
		if source.Secret != nil {
			r.secrets = append(r.secrets, source.Secret.Name)
		}
		if source.ConfigMap != nil {
			r.configMaps = append(r.configMaps, source.ConfigMap.Name)
		}
	}
}

// podSecurityContext summarizes pod-level posture. It is nil when the spec
// declares no security context and enables no host namespace.
func podSecurityContext(spec *corev1.PodSpec) *kuberneteslive.PodSecurityContext {
	sc := spec.SecurityContext
	if sc == nil && !spec.HostNetwork && !spec.HostPID && !spec.HostIPC {
		return nil
	}
	out := &kuberneteslive.PodSecurityContext{
		HostNetwork: spec.HostNetwork,
		HostPID:     spec.HostPID,
		HostIPC:     spec.HostIPC,
	}
	if sc != nil {
		out.RunAsNonRoot = sc.RunAsNonRoot
		out.RunAsUser = sc.RunAsUser
		out.FSGroup = sc.FSGroup
	}
	return out
}

// containerSecurityContext summarizes container posture; nil when undeclared.
func containerSecurityContext(sc *corev1.SecurityContext) *kuberneteslive.ContainerSecurityContext {
	if sc == nil {
		return nil
	}
	out := &kuberneteslive.ContainerSecurityContext{
		Privileged:               sc.Privileged,
		AllowPrivilegeEscalation: sc.AllowPrivilegeEscalation,
		ReadOnlyRootFilesystem:   sc.ReadOnlyRootFilesystem,
		RunAsNonRoot:             sc.RunAsNonRoot,
		RunAsUser:                sc.RunAsUser,
	}
	if caps := sc.Capabilities; caps != nil {
		for _, c := range caps.Drop {
			out.DroppedCapabilities = append(out.DroppedCapabilities, string(c))
		}
		for _, c := range caps.Add {
			out.AddedCapabilities = append(out.AddedCapabilities, string(c))
		}
	}
	return out
}

// applyContainerResources copies canonical CPU and memory quantity strings.
func applyContainerResources(summary *kuberneteslive.ContainerSummary, resources corev1.ResourceRequirements) {
	summary.CPURequest = quantity(resources.Requests, corev1.ResourceCPU)
	summary.CPULimit = quantity(resources.Limits, corev1.ResourceCPU)
	summary.MemoryRequest = quantity(resources.Requests, corev1.ResourceMemory)
	summary.MemoryLimit = quantity(resources.Limits, corev1.ResourceMemory)
}

// quantity returns the canonical quantity string for name, or "" when absent.
func quantity(list corev1.ResourceList, name corev1.ResourceName) string {
	q, ok := list[name]
	if !ok {
		return ""
	}
	return q.String()
}

// applyPodStatus copies the OBSERVED node, restart counts, and conditions of
// a Pod. The pod restart count sums regular container statuses, like the
// kubectl RESTARTS column; each container also gets its own count by name.
func applyPodStatus(workload *kuberneteslive.WorkloadObject, pod *corev1.Pod) {
	workload.NodeName = pod.Spec.NodeName
	restarts := make(map[string]int32, len(pod.Status.ContainerStatuses)+len(pod.Status.InitContainerStatuses))
	for i := range pod.Status.InitContainerStatuses {
		cs := &pod.Status.InitContainerStatuses[i]
		restarts[cs.Name] = cs.RestartCount
	}
	if len(pod.Status.ContainerStatuses) > 0 {
		var total int32
		for i := range pod.Status.ContainerStatuses {
			cs := &pod.Status.ContainerStatuses[i]
			restarts[cs.Name] = cs.RestartCount
			total += cs.RestartCount
		}
		workload.RestartCount = &total
	}
	for i := range workload.Containers {
		if count, ok := restarts[workload.Containers[i].Name]; ok {
			workload.Containers[i].RestartCount = &count
		}
	}
	workload.Conditions = podConditions(pod.Status.Conditions)
}

func podConditions(conditions []corev1.PodCondition) []kuberneteslive.ConditionSummary {
	if len(conditions) == 0 {
		return nil
	}
	out := make([]kuberneteslive.ConditionSummary, 0, len(conditions))
	for _, condition := range conditions {
		// Message is free text and is never collected.
		out = append(out, kuberneteslive.ConditionSummary{
			Type:   string(condition.Type),
			Status: string(condition.Status),
			Reason: condition.Reason,
		})
	}
	return out
}
