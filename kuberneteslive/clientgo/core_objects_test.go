// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"errors"
	"math"
	"reflect"
	"strconv"
	"testing"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// coreFamilyCalls calls every optional core object list family on adapter.
func coreFamilyCalls(adapter *Adapter) map[string]func(context.Context) (bool, string, error) {
	wrap := func(partial bool, reason string, err error) (bool, string, error) { return partial, reason, err }
	return map[string]func(context.Context) (bool, string, error){
		"nodes": func(ctx context.Context) (bool, string, error) {
			r, err := adapter.ListNodes(ctx)
			return wrap(r.Partial, r.Reason, err)
		},
		"persistentvolumeclaims": func(ctx context.Context) (bool, string, error) {
			r, err := adapter.ListPersistentVolumeClaims(ctx)
			return wrap(r.Partial, r.Reason, err)
		},
		"persistentvolumes": func(ctx context.Context) (bool, string, error) {
			r, err := adapter.ListPersistentVolumes(ctx)
			return wrap(r.Partial, r.Reason, err)
		},
		"configmaps": func(ctx context.Context) (bool, string, error) {
			r, err := adapter.ListConfigMaps(ctx)
			return wrap(r.Partial, r.Reason, err)
		},
		"networkpolicies": func(ctx context.Context) (bool, string, error) {
			r, err := adapter.ListNetworkPolicies(ctx)
			return wrap(r.Partial, r.Reason, err)
		},
		"horizontalpodautoscalers": func(ctx context.Context) (bool, string, error) {
			r, err := adapter.ListHorizontalPodAutoscalers(ctx)
			return wrap(r.Partial, r.Reason, err)
		},
		"poddisruptionbudgets": func(ctx context.Context) (bool, string, error) {
			r, err := adapter.ListPodDisruptionBudgets(ctx)
			return wrap(r.Partial, r.Reason, err)
		},
	}
}

func TestCoreObjectFamiliesDegradeOnForbiddenAndNotFound(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	for _, tc := range []struct {
		name       string
		err        func(resource string) error
		wantErr    bool
		wantReason string
	}{
		{"forbidden", func(r string) error {
			return apierrors.NewForbidden(schema.GroupResource{Resource: r}, "", errors.New("denied"))
		}, false, kuberneteslive.WarningForbiddenResource},
		{"not served", func(r string) error {
			return apierrors.NewNotFound(schema.GroupResource{Resource: r}, "")
		}, false, kuberneteslive.WarningResourceUnavailable},
		{"backend down", func(string) error { return errors.New("backend down") }, true, ""},
	} {
		client := fake.NewClientset()
		client.PrependReactor("list", "*", func(action k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, tc.err(action.GetResource().Resource)
		})
		for family, call := range coreFamilyCalls(NewAdapter(client)) {
			partial, reason, err := call(ctx)
			if tc.wantErr {
				if err == nil {
					t.Errorf("%s/%s error = nil, want the backend failure", tc.name, family)
				}
				continue
			}
			if err != nil || !partial || reason != tc.wantReason {
				t.Errorf("%s/%s = (%v, %q, %v), want partial %q", tc.name, family, partial, reason, err, tc.wantReason)
			}
		}
	}

	// NotFound stays a hard error for baseline families.
	client := fake.NewClientset()
	client.PrependReactor("list", "services", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "services"}, "")
	})
	if _, err := NewAdapter(client).ListServices(ctx); err == nil {
		t.Fatal("services NotFound error = nil, want baseline families unchanged")
	}
}

func TestCoreObjectFamiliesPaginateWithThePageSize(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	var limits []int64
	client.PrependReactor("list", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		opts := listOptionsOf(action)
		limits = append(limits, opts.Limit)
		start, _ := strconv.Atoi(opts.Continue)
		list := &corev1.ConfigMapList{}
		for i := start; i < start+2 && i < 5; i++ {
			list.Items = append(list.Items, corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{
				Namespace: "ns", Name: "cm-" + strconv.Itoa(i), UID: types.UID("uid-" + strconv.Itoa(i)),
			}})
		}
		if start+2 < 5 {
			list.Continue = strconv.Itoa(start + 2)
		}
		return true, list, nil
	})
	adapter := NewAdapter(client)
	adapter.pageSize = 2
	result, err := adapter.ListConfigMaps(context.Background())
	if err != nil || result.Partial {
		t.Fatalf("ListConfigMaps() = partial %v, err %v", result.Partial, err)
	}
	if len(result.Items) != 5 || !reflect.DeepEqual(limits, []int64{2, 2, 2}) {
		t.Fatalf("items = %d, limits = %v; want 5 items over three Limit=2 pages", len(result.Items), limits)
	}
}

func TestAdapterMapsCoreObjectFamilies(t *testing.T) {
	t.Parallel()

	storageClass := "gp3"
	immutable := true
	minReplicas := int32(2)
	minAvailable := intstr.FromInt32(0)
	client := fake.NewClientset(
		&corev1.Node{
			ObjectMeta: metav1.ObjectMeta{Name: "node-a", UID: "uid-node", Labels: map[string]string{"node.kubernetes.io/instance-type": "m5.large"}},
			Spec:       corev1.NodeSpec{ProviderID: "aws:///us-east-1a/i-0abc", Unschedulable: true},
			Status: corev1.NodeStatus{
				NodeInfo:   corev1.NodeSystemInfo{KubeletVersion: "v1.31.2"},
				Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue, Reason: "KubeletReady", Message: "free text"}},
			},
		},
		&corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "data", UID: "uid-pvc"},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &storageClass, VolumeName: "pv-1",
				AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:   corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}},
			},
			Status: corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound, Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")}},
		},
		&corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: "pv-1", UID: "uid-pv"},
			Spec: corev1.PersistentVolumeSpec{
				StorageClassName: "gp3", PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimDelete,
				Capacity:               corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("10Gi")},
				ClaimRef:               &corev1.ObjectReference{Namespace: "shop", Name: "data"},
				PersistentVolumeSource: corev1.PersistentVolumeSource{CSI: &corev1.CSIPersistentVolumeSource{Driver: "ebs.csi.aws.com", VolumeHandle: "vol-0abc"}},
			},
			Status: corev1.PersistentVolumeStatus{Phase: corev1.VolumeBound},
		},
		&corev1.ConfigMap{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "cfg", UID: "uid-cm"},
			Data:       map[string]string{"b.yaml": "value-b", "a.yaml": "value-a"},
			BinaryData: map[string][]byte{"logo.png": []byte("bytes")},
			Immutable:  &immutable,
		},
		&networkingv1.NetworkPolicy{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "deny", UID: "uid-np"},
			Spec: networkingv1.NetworkPolicySpec{
				PodSelector: metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}},
				PolicyTypes: []networkingv1.PolicyType{networkingv1.PolicyTypeIngress},
				Ingress:     []networkingv1.NetworkPolicyIngressRule{{}, {}},
			},
		},
		&autoscalingv2.HorizontalPodAutoscaler{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web", UID: "uid-hpa"},
			Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
				ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{Kind: "Deployment", Name: "web", APIVersion: "apps/v1"},
				MinReplicas:    &minReplicas, MaxReplicas: 6,
			},
			Status: autoscalingv2.HorizontalPodAutoscalerStatus{CurrentReplicas: 3, DesiredReplicas: 4},
		},
		&policyv1.PodDisruptionBudget{
			ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web", UID: "uid-pdb"},
			Spec:       policyv1.PodDisruptionBudgetSpec{MinAvailable: &minAvailable, Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": "web"}}},
			Status:     policyv1.PodDisruptionBudgetStatus{CurrentHealthy: 2, DesiredHealthy: 1, DisruptionsAllowed: 1, ExpectedPods: 2},
		},
	)
	adapter := NewAdapter(client)
	ctx := context.Background()

	nodes, _ := adapter.ListNodes(ctx)
	wantNode := kuberneteslive.NodeObject{
		Meta:       kuberneteslive.ObjectMeta{Version: "v1", Resource: "nodes", Name: "node-a", UID: "uid-node", Labels: map[string]string{"node.kubernetes.io/instance-type": "m5.large"}, OwnerReferences: []kuberneteslive.OwnerReference{}},
		ProviderID: "aws:///us-east-1a/i-0abc", KubeletVersion: "v1.31.2", Unschedulable: true,
		Conditions: []kuberneteslive.ConditionSummary{{Type: "Ready", Status: "True", Reason: "KubeletReady"}},
	}
	if len(nodes.Items) != 1 || !reflect.DeepEqual(nodes.Items[0], wantNode) {
		t.Errorf("nodes = %+v, want %+v", nodes.Items, wantNode)
	}
	pvcs, _ := adapter.ListPersistentVolumeClaims(ctx)
	if got := pvcs.Items[0]; got.StorageClass != "gp3" || got.RequestedStorage != "10Gi" || got.CapacityStorage != "10Gi" || got.Phase != "Bound" || got.AccessModes[0] != "ReadWriteOnce" {
		t.Errorf("pvc = %+v", got)
	}
	pvs, _ := adapter.ListPersistentVolumes(ctx)
	if got := pvs.Items[0]; got.CSIVolumeHandle != "vol-0abc" || got.CSIDriver != "ebs.csi.aws.com" || got.ClaimName != "data" || got.ReclaimPolicy != "Delete" || got.CapacityStorage != "10Gi" {
		t.Errorf("pv = %+v", got)
	}
	cms, _ := adapter.ListConfigMaps(ctx)
	if got := cms.Items[0]; !reflect.DeepEqual(got.DataKeys, []string{"a.yaml", "b.yaml"}) || !reflect.DeepEqual(got.BinaryDataKeys, []string{"logo.png"}) || got.Immutable == nil {
		t.Errorf("configmap = %+v", got)
	}
	nps, _ := adapter.ListNetworkPolicies(ctx)
	if got := nps.Items[0]; got.IngressRuleCount != 2 || got.EgressRuleCount != 0 || got.PodSelector["app"] != "web" || got.PolicyTypes[0] != "Ingress" {
		t.Errorf("networkpolicy = %+v", got)
	}
	hpas, _ := adapter.ListHorizontalPodAutoscalers(ctx)
	if got := hpas.Items[0]; got.Meta.Version != "v2" || got.Meta.APIGroup != "autoscaling" || *got.MinReplicas != 2 || got.MaxReplicas != 6 || got.DesiredReplicas != 4 || got.ScaleTargetAPIVersion != "apps/v1" {
		t.Errorf("hpa = %+v", got)
	}
	pdbs, _ := adapter.ListPodDisruptionBudgets(ctx)
	if got := pdbs.Items[0]; got.MinAvailable != "0" || got.MaxUnavailable != "" || got.ExpectedPods != 2 || got.Selector["app"] != "web" {
		t.Errorf("pdb = %+v (an explicit minAvailable 0 must survive)", got)
	}
}

// TestRuleCountSaturates pins the int -> int32 conversion for NetworkPolicy
// rule counts: in-range lengths pass through and an out-of-range length
// saturates instead of wrapping.
func TestRuleCountSaturates(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		in   int
		want int32
	}{{0, 0}, {3, 3}, {math.MaxInt32, math.MaxInt32}, {math.MaxInt32 + 1, math.MaxInt32}, {-1, 0}} {
		if got := ruleCount(tc.in); got != tc.want {
			t.Fatalf("ruleCount(%d) = %d, want %d", tc.in, got, tc.want)
		}
	}
}
