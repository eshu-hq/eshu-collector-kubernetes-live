// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"math"
	"sort"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// Core object families added by #39. Each list is paginated with the
// adapter's page size and goes through paginateOptional, so a forbidden or
// unserved family (403 or NotFound, for example autoscaling/v2 or policy/v1 on
// an older cluster) degrades to a partial result instead of failing the
// snapshot. This file never touches the Secrets API: Secret metadata is
// inferred from references in the collector package.

// paginateOptional is paginate plus NotFound -> partial with
// kuberneteslive.WarningResourceUnavailable. It is used for the #39 core families
// and the #40 optional CRD lists (optional.go), where a resource can vanish
// between discovery and list; a NotFound on the in-tree families stays a
// hard error.
func (a *Adapter) paginateOptional(ctx context.Context, page func(metav1.ListOptions) (string, error)) (bool, string, error) {
	partial, reason, err := a.paginate(ctx, page)
	if err != nil && apierrors.IsNotFound(err) {
		return true, kuberneteslive.WarningResourceUnavailable, nil
	}
	return partial, reason, err
}

// listFamily drives one optional family and maps each page with add.
func listFamily[T any](a *Adapter, ctx context.Context, page func(metav1.ListOptions, *[]T) (string, error)) (kuberneteslive.ListResult[T], error) {
	var items []T
	partial, reason, err := a.paginateOptional(ctx, func(opts metav1.ListOptions) (string, error) {
		return page(opts, &items)
	})
	if err != nil {
		return kuberneteslive.ListResult[T]{}, err
	}
	return kuberneteslive.ListResult[T]{Items: items, Partial: partial, Reason: reason}, nil
}

// ListNodes lists cluster nodes.
func (a *Adapter) ListNodes(ctx context.Context) (kuberneteslive.ListResult[kuberneteslive.NodeObject], error) {
	return listFamily(a, ctx, func(opts metav1.ListOptions, items *[]kuberneteslive.NodeObject) (string, error) {
		list, err := a.clientset.CoreV1().Nodes().List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			node := &list.Items[i]
			conditions := make([]kuberneteslive.ConditionSummary, 0, len(node.Status.Conditions))
			for _, c := range node.Status.Conditions {
				conditions = append(conditions, kuberneteslive.ConditionSummary{Type: string(c.Type), Status: string(c.Status), Reason: c.Reason})
			}
			*items = append(*items, kuberneteslive.NodeObject{
				Meta:           objectMeta("", "v1", "nodes", node.ObjectMeta),
				ProviderID:     node.Spec.ProviderID,
				KubeletVersion: node.Status.NodeInfo.KubeletVersion,
				Unschedulable:  node.Spec.Unschedulable,
				Conditions:     conditions,
			})
		}
		return list.Continue, nil
	})
}

// ListPersistentVolumeClaims lists claims across all namespaces.
func (a *Adapter) ListPersistentVolumeClaims(ctx context.Context) (kuberneteslive.ListResult[kuberneteslive.PersistentVolumeClaimObject], error) {
	return listFamily(a, ctx, func(opts metav1.ListOptions, items *[]kuberneteslive.PersistentVolumeClaimObject) (string, error) {
		list, err := a.clientset.CoreV1().PersistentVolumeClaims(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			pvc := &list.Items[i]
			*items = append(*items, kuberneteslive.PersistentVolumeClaimObject{
				Meta:             objectMeta("", "v1", "persistentvolumeclaims", pvc.ObjectMeta),
				StorageClass:     derefString(pvc.Spec.StorageClassName),
				VolumeName:       pvc.Spec.VolumeName,
				Phase:            string(pvc.Status.Phase),
				AccessModes:      accessModes(pvc.Spec.AccessModes),
				RequestedStorage: quantity(pvc.Spec.Resources.Requests, corev1.ResourceStorage),
				CapacityStorage:  quantity(pvc.Status.Capacity, corev1.ResourceStorage),
			})
		}
		return list.Continue, nil
	})
}

// ListPersistentVolumes lists cluster PersistentVolumes.
func (a *Adapter) ListPersistentVolumes(ctx context.Context) (kuberneteslive.ListResult[kuberneteslive.PersistentVolumeObject], error) {
	return listFamily(a, ctx, func(opts metav1.ListOptions, items *[]kuberneteslive.PersistentVolumeObject) (string, error) {
		list, err := a.clientset.CoreV1().PersistentVolumes().List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			pv := &list.Items[i]
			object := kuberneteslive.PersistentVolumeObject{
				Meta:            objectMeta("", "v1", "persistentvolumes", pv.ObjectMeta),
				StorageClass:    pv.Spec.StorageClassName,
				Phase:           string(pv.Status.Phase),
				ReclaimPolicy:   string(pv.Spec.PersistentVolumeReclaimPolicy),
				CapacityStorage: quantity(pv.Spec.Capacity, corev1.ResourceStorage),
				AccessModes:     accessModes(pv.Spec.AccessModes),
			}
			if ref := pv.Spec.ClaimRef; ref != nil {
				object.ClaimNamespace, object.ClaimName = ref.Namespace, ref.Name
			}
			if csi := pv.Spec.CSI; csi != nil {
				object.CSIDriver, object.CSIVolumeHandle = csi.Driver, csi.VolumeHandle
			}
			*items = append(*items, object)
		}
		return list.Continue, nil
	})
}

// ListConfigMaps lists ConfigMaps across all namespaces, mapping data KEY
// names only. The Data and BinaryData values are never read: only the map
// keys are ranged over.
func (a *Adapter) ListConfigMaps(ctx context.Context) (kuberneteslive.ListResult[kuberneteslive.ConfigMapObject], error) {
	return listFamily(a, ctx, func(opts metav1.ListOptions, items *[]kuberneteslive.ConfigMapObject) (string, error) {
		list, err := a.clientset.CoreV1().ConfigMaps(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			cm := &list.Items[i]
			*items = append(*items, kuberneteslive.ConfigMapObject{
				Meta:           objectMeta("", "v1", "configmaps", cm.ObjectMeta),
				DataKeys:       mapKeys(cm.Data),
				BinaryDataKeys: mapKeys(cm.BinaryData),
				Immutable:      cm.Immutable,
			})
		}
		return list.Continue, nil
	})
}

// ListNetworkPolicies lists NetworkPolicies across all namespaces.
func (a *Adapter) ListNetworkPolicies(ctx context.Context) (kuberneteslive.ListResult[kuberneteslive.NetworkPolicyObject], error) {
	return listFamily(a, ctx, func(opts metav1.ListOptions, items *[]kuberneteslive.NetworkPolicyObject) (string, error) {
		list, err := a.clientset.NetworkingV1().NetworkPolicies(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			*items = append(*items, networkPolicyObject(&list.Items[i]))
		}
		return list.Continue, nil
	})
}

func networkPolicyObject(np *networkingv1.NetworkPolicy) kuberneteslive.NetworkPolicyObject {
	types := make([]string, 0, len(np.Spec.PolicyTypes))
	for _, t := range np.Spec.PolicyTypes {
		types = append(types, string(t))
	}
	return kuberneteslive.NetworkPolicyObject{
		Meta:             objectMeta("networking.k8s.io", "v1", "networkpolicies", np.ObjectMeta),
		PodSelector:      copyStringMap(np.Spec.PodSelector.MatchLabels),
		PolicyTypes:      types,
		IngressRuleCount: ruleCount(len(np.Spec.Ingress)),
		EgressRuleCount:  ruleCount(len(np.Spec.Egress)),
	}
}

// ruleCount converts a rule-slice length to int32, saturating at
// math.MaxInt32 so the conversion can never wrap.
func ruleCount(n int) int32 {
	if n > math.MaxInt32 {
		return math.MaxInt32
	}
	if n < 0 {
		return 0
	}
	return int32(n)
}

// ListHorizontalPodAutoscalers lists autoscaling/v2 HorizontalPodAutoscalers.
// A cluster that does not serve autoscaling/v2 yields a partial
// resource_unavailable result rather than a v1 fallback, so the object
// identity (which carries the API version) never depends on the server.
func (a *Adapter) ListHorizontalPodAutoscalers(ctx context.Context) (kuberneteslive.ListResult[kuberneteslive.HPAObject], error) {
	return listFamily(a, ctx, func(opts metav1.ListOptions, items *[]kuberneteslive.HPAObject) (string, error) {
		list, err := a.clientset.AutoscalingV2().HorizontalPodAutoscalers(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			*items = append(*items, hpaObject(&list.Items[i]))
		}
		return list.Continue, nil
	})
}

func hpaObject(hpa *autoscalingv2.HorizontalPodAutoscaler) kuberneteslive.HPAObject {
	return kuberneteslive.HPAObject{
		Meta:                  objectMeta("autoscaling", "v2", "horizontalpodautoscalers", hpa.ObjectMeta),
		ScaleTargetKind:       hpa.Spec.ScaleTargetRef.Kind,
		ScaleTargetName:       hpa.Spec.ScaleTargetRef.Name,
		ScaleTargetAPIVersion: hpa.Spec.ScaleTargetRef.APIVersion,
		MinReplicas:           hpa.Spec.MinReplicas,
		MaxReplicas:           hpa.Spec.MaxReplicas,
		CurrentReplicas:       hpa.Status.CurrentReplicas,
		DesiredReplicas:       hpa.Status.DesiredReplicas,
	}
}

// ListPodDisruptionBudgets lists policy/v1 PodDisruptionBudgets.
func (a *Adapter) ListPodDisruptionBudgets(ctx context.Context) (kuberneteslive.ListResult[kuberneteslive.PDBObject], error) {
	return listFamily(a, ctx, func(opts metav1.ListOptions, items *[]kuberneteslive.PDBObject) (string, error) {
		list, err := a.clientset.PolicyV1().PodDisruptionBudgets(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			*items = append(*items, pdbObject(&list.Items[i]))
		}
		return list.Continue, nil
	})
}

func pdbObject(pdb *policyv1.PodDisruptionBudget) kuberneteslive.PDBObject {
	return kuberneteslive.PDBObject{
		Meta:               objectMeta("policy", "v1", "poddisruptionbudgets", pdb.ObjectMeta),
		Selector:           selectorLabels(pdb.Spec.Selector),
		MinAvailable:       declaredIntOrString(pdb.Spec.MinAvailable),
		MaxUnavailable:     declaredIntOrString(pdb.Spec.MaxUnavailable),
		CurrentHealthy:     pdb.Status.CurrentHealthy,
		DesiredHealthy:     pdb.Status.DesiredHealthy,
		DisruptionsAllowed: pdb.Status.DisruptionsAllowed,
		ExpectedPods:       pdb.Status.ExpectedPods,
	}
}

// declaredIntOrString renders a declared IntOrString, keeping an explicit 0
// (a PDB minAvailable of 0 is meaningful); "" only when undeclared.
func declaredIntOrString(value *intstr.IntOrString) string {
	if value == nil {
		return ""
	}
	return value.String()
}

func accessModes(modes []corev1.PersistentVolumeAccessMode) []string {
	out := make([]string, 0, len(modes))
	for _, mode := range modes {
		out = append(out, string(mode))
	}
	return out
}

// mapKeys returns the sorted keys of a map without reading its values.
func mapKeys[V any](input map[string]V) []string {
	if len(input) == 0 {
		return nil
	}
	keys := make([]string, 0, len(input))
	for key := range input {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
