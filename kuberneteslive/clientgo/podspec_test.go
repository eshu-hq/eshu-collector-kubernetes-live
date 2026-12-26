// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

func enrichedPod() *corev1.Pod {
	runAsNonRoot := true
	fsGroup := int64(2000)
	privileged := false
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web-1", UID: "uid-pod"},
		Spec: corev1.PodSpec{
			NodeName:         "node-a",
			HostNetwork:      true,
			SecurityContext:  &corev1.PodSecurityContext{RunAsNonRoot: &runAsNonRoot, FSGroup: &fsGroup},
			ImagePullSecrets: []corev1.LocalObjectReference{{Name: "pull-secret"}},
			InitContainers: []corev1.Container{{Name: "init", Image: "init:1", Env: []corev1.EnvVar{{
				Name: "TOKEN", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "init-secret"}, Key: "t"}},
			}}}},
			Containers: []corev1.Container{{
				Name: "app", Image: "web:1",
				Env: []corev1.EnvVar{
					{Name: "PLAIN", Value: "CANARY_SECRET_VALUE_DO_NOT_LEAK"},
					{Name: "MODE", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}, Key: "mode"}}},
				},
				EnvFrom: []corev1.EnvFromSource{
					{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "db-creds"}}},
					{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "feature-flags"}}},
				},
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("0.25"), corev1.ResourceMemory: resource.MustParse("128Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("512Mi")},
				},
				SecurityContext: &corev1.SecurityContext{Privileged: &privileged, Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
			}},
			Volumes: []corev1.Volume{
				{Name: "certs", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "tls-certs"}}},
				{Name: "cfg", VolumeSource: corev1.VolumeSource{ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: "app-config"}}}},
				{Name: "data", VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: "data"}}},
			},
		},
		Status: corev1.PodStatus{
			ContainerStatuses:     []corev1.ContainerStatus{{Name: "app", RestartCount: 3}},
			InitContainerStatuses: []corev1.ContainerStatus{{Name: "init", RestartCount: 1}},
			Conditions:            []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionFalse, Reason: "ContainersNotReady", Message: "CANARY_SECRET_VALUE_DO_NOT_LEAK"}},
		},
	}
}

func TestAdapterMapsPodSpecEnrichment(t *testing.T) {
	t.Parallel()

	result, err := NewAdapter(fake.NewClientset(enrichedPod())).ListPods(context.Background())
	if err != nil || len(result.Items) != 1 {
		t.Fatalf("ListPods() = %d items, err %v", len(result.Items), err)
	}
	pod := result.Items[0]
	if pod.NodeName != "node-a" {
		t.Errorf("NodeName = %q", pod.NodeName)
	}
	if want := []string{"init-secret", "db-creds", "tls-certs", "pull-secret"}; !reflect.DeepEqual(pod.SecretRefs, want) {
		t.Errorf("SecretRefs = %v, want %v", pod.SecretRefs, want)
	}
	if want := []string{"app-config", "feature-flags", "app-config"}; !reflect.DeepEqual(pod.ConfigMapRefs, want) {
		t.Errorf("ConfigMapRefs = %v, want %v", pod.ConfigMapRefs, want)
	}
	if want := []string{"data"}; !reflect.DeepEqual(pod.PVCRefs, want) {
		t.Errorf("PVCRefs = %v, want %v", pod.PVCRefs, want)
	}
	if sc := pod.SecurityContext; sc == nil || !sc.HostNetwork || sc.FSGroup == nil || *sc.FSGroup != 2000 || sc.RunAsUser != nil {
		t.Errorf("SecurityContext = %+v", sc)
	}
	if pod.RestartCount == nil || *pod.RestartCount != 3 {
		t.Errorf("RestartCount = %v, want 3 (regular containers only)", pod.RestartCount)
	}
	if want := []kuberneteslive.ConditionSummary{{Type: "Ready", Status: "False", Reason: "ContainersNotReady"}}; !reflect.DeepEqual(pod.Conditions, want) {
		t.Errorf("Conditions = %+v, want %+v (no message)", pod.Conditions, want)
	}
	init, app := pod.Containers[0], pod.Containers[1]
	if init.RestartCount == nil || *init.RestartCount != 1 || app.RestartCount == nil || *app.RestartCount != 3 {
		t.Errorf("container restart counts = %v / %v", init.RestartCount, app.RestartCount)
	}
	if app.CPURequest != "250m" || app.MemoryRequest != "128Mi" || app.MemoryLimit != "512Mi" || app.CPULimit != "" {
		t.Errorf("app resources = %+v", app)
	}
	if sc := app.SecurityContext; sc == nil || sc.Privileged == nil || *sc.Privileged || !reflect.DeepEqual(sc.DroppedCapabilities, []string{"ALL"}) {
		t.Errorf("app SecurityContext = %+v", sc)
	}
	if init.SecurityContext != nil {
		t.Errorf("init SecurityContext = %+v, want nil when undeclared", init.SecurityContext)
	}
}

// projectedEphemeralPod references Secrets and ConfigMaps only through a
// projected volume and an ephemeral (debug) container.
func projectedEphemeralPod() *corev1.Pod {
	secretRef := func(name string) corev1.LocalObjectReference { return corev1.LocalObjectReference{Name: name} }
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "debug-1", UID: "uid-debug"},
		Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "app", Image: "web:1"}},
			EphemeralContainers: []corev1.EphemeralContainer{{EphemeralContainerCommon: corev1.EphemeralContainerCommon{
				Name: "debugger", Image: "busybox:1",
				Env: []corev1.EnvVar{
					{Name: "S", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{LocalObjectReference: secretRef("eph-secret"), Key: "k"}}},
					{Name: "C", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{LocalObjectReference: secretRef("eph-config"), Key: "k"}}},
				},
				EnvFrom: []corev1.EnvFromSource{
					{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: secretRef("eph-envfrom-secret")}},
					{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: secretRef("eph-envfrom-config")}},
				},
			}}},
			Volumes: []corev1.Volume{{Name: "bundle", VolumeSource: corev1.VolumeSource{Projected: &corev1.ProjectedVolumeSource{
				Sources: []corev1.VolumeProjection{
					{Secret: &corev1.SecretProjection{LocalObjectReference: secretRef("proj-secret")}},
					{ConfigMap: &corev1.ConfigMapProjection{LocalObjectReference: secretRef("proj-config")}},
					{ServiceAccountToken: &corev1.ServiceAccountTokenProjection{Path: "token"}},
				},
			}}}},
		},
	}
}

// TestProjectedAndEphemeralRefsReachFactsAndSecretMetadata proves projected
// volume sources and ephemeral containers populate secret_refs and
// configmap_refs on the adapter view, the pod_template fact, and the inferred
// secret_metadata facts.
func TestProjectedAndEphemeralRefsReachFactsAndSecretMetadata(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "shop", UID: "uid-ns"}}, projectedEphemeralPod())
	pods, err := NewAdapter(client).ListPods(context.Background())
	if err != nil || len(pods.Items) != 1 {
		t.Fatalf("ListPods() = %d items, err %v", len(pods.Items), err)
	}
	wantSecrets := []string{"eph-envfrom-secret", "eph-secret", "proj-secret"}
	wantConfigMaps := []string{"eph-config", "eph-envfrom-config", "proj-config"}
	if got := sortedCopy(pods.Items[0].SecretRefs); !reflect.DeepEqual(got, wantSecrets) {
		t.Errorf("SecretRefs = %v, want %v", got, wantSecrets)
	}
	if got := sortedCopy(pods.Items[0].ConfigMapRefs); !reflect.DeepEqual(got, wantConfigMaps) {
		t.Errorf("ConfigMapRefs = %v, want %v", got, wantConfigMaps)
	}

	handler := kubelive.Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return NewAdapter(client, WithDynamicClient(newOptionalDynamic())), nil
		}),
	}
	result, err := handler.Handle(context.Background(), kubelive.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1, Claim: canaryClaim(t), Contract: kubelive.Contract(),
		Config: map[string]any{"cluster_id": "canary-cluster", "source_uri": "https://kubernetes.default.svc"},
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, statuses %+v; want complete", result.State, result.Statuses)
	}
	podTemplates := 0
	var secretNames []string
	for _, fact := range result.Facts {
		raw, _ := json.Marshal(fact.Payload)
		var payload struct {
			Name          string   `json:"name"`
			SecretRefs    []string `json:"secret_refs"`
			ConfigMapRefs []string `json:"configmap_refs"`
		}
		_ = json.Unmarshal(raw, &payload)
		switch fact.Kind {
		case kubelive.FactKindSecretMetadata:
			secretNames = append(secretNames, payload.Name)
		case kubelive.FactKindPodTemplate:
			podTemplates++
			if !reflect.DeepEqual(payload.SecretRefs, wantSecrets) || !reflect.DeepEqual(payload.ConfigMapRefs, wantConfigMaps) {
				t.Errorf("pod_template refs = %v / %v, want %v / %v", payload.SecretRefs, payload.ConfigMapRefs, wantSecrets, wantConfigMaps)
			}
		}
	}
	if podTemplates != 1 {
		t.Errorf("pod_template facts = %d, want 1", podTemplates)
	}
	if got := sortedCopy(secretNames); !reflect.DeepEqual(got, wantSecrets) {
		t.Errorf("secret_metadata names = %v, want %v", got, wantSecrets)
	}
}

func sortedCopy(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

func TestPodSecurityContextIsNilWhenUndeclared(t *testing.T) {
	t.Parallel()

	if got := podSecurityContext(&corev1.PodSpec{}); got != nil {
		t.Fatalf("podSecurityContext(empty) = %+v, want nil", got)
	}
}

func TestAdapterMapsServiceAndIngressObjects(t *testing.T) {
	t.Parallel()

	className := "alb"
	prefix := networkingv1.PathTypePrefix
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web", UID: "uid-svc", Annotations: map[string]string{
			"service.beta.kubernetes.io/aws-load-balancer-type": "nlb",
			"kubectl.kubernetes.io/last-applied-configuration":  "CANARY_SECRET_VALUE_DO_NOT_LEAK",
		}},
		Spec: corev1.ServiceSpec{
			Type: corev1.ServiceTypeLoadBalancer, ClusterIP: "10.0.0.10", Selector: map[string]string{"app": "web"},
			Ports: []corev1.ServicePort{
				{Name: "http", Protocol: corev1.ProtocolTCP, Port: 80, TargetPort: intstr.FromString("http"), NodePort: 30080},
				{Name: "metrics", Protocol: corev1.ProtocolTCP, Port: 9090, TargetPort: intstr.FromInt32(9090)},
				{Name: "bare", Port: 7000},
			},
		},
		Status: corev1.ServiceStatus{LoadBalancer: corev1.LoadBalancerStatus{Ingress: []corev1.LoadBalancerIngress{{Hostname: "a.elb.example.test"}, {IP: "203.0.113.7"}}}},
	}
	ing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "web", UID: "uid-ing", Annotations: map[string]string{"alb.ingress.kubernetes.io/scheme": "internal"}},
		Spec: networkingv1.IngressSpec{
			IngressClassName: &className,
			TLS:              []networkingv1.IngressTLS{{Hosts: []string{"tls.example.test"}, SecretName: "shop-tls"}},
			Rules: []networkingv1.IngressRule{{Host: "shop.example.test", IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Path: "/", PathType: &prefix, Backend: networkingv1.IngressBackend{
					Service: &networkingv1.IngressServiceBackend{Name: "web", Port: networkingv1.ServiceBackendPort{Number: 80}},
				}}},
			}}}},
		},
	}
	legacy := &networkingv1.Ingress{ObjectMeta: metav1.ObjectMeta{
		Namespace: "shop", Name: "legacy", UID: "uid-legacy",
		Annotations: map[string]string{"kubernetes.io/ingress.class": "nginx"},
	}}
	blankClass := "   "
	blank := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "blank", UID: "uid-blank", Annotations: map[string]string{"kubernetes.io/ingress.class": "traefik"}},
		Spec:       networkingv1.IngressSpec{IngressClassName: &blankClass},
	}
	adapter := NewAdapter(fake.NewClientset(svc, ing, legacy, blank))
	services, _ := adapter.ListServices(context.Background())
	got := services.Items[0]
	wantPorts := []kuberneteslive.ServicePortSummary{
		{Name: "http", Protocol: "TCP", Port: 80, TargetPort: "http", NodePort: 30080},
		{Name: "metrics", Protocol: "TCP", Port: 9090, TargetPort: "9090"},
		{Name: "bare", Port: 7000},
	}
	if !reflect.DeepEqual(got.Ports, wantPorts) || got.Type != "LoadBalancer" || got.ClusterIP != "10.0.0.10" {
		t.Errorf("service = %+v", got)
	}
	if !reflect.DeepEqual(got.LoadBalancerIngresses, []string{"a.elb.example.test", "203.0.113.7"}) {
		t.Errorf("LoadBalancerIngresses = %v", got.LoadBalancerIngresses)
	}
	if !reflect.DeepEqual(got.Annotations, map[string]string{"service.beta.kubernetes.io/aws-load-balancer-type": "nlb"}) {
		t.Errorf("service annotations = %v, want the allowlisted key only", got.Annotations)
	}
	ingresses, _ := adapter.ListIngresses(context.Background())
	byName := map[string]kuberneteslive.IngressObject{}
	for _, item := range ingresses.Items {
		byName[item.Meta.Name] = item
	}
	web := byName["web"]
	if web.IngressClass != "alb" || !reflect.DeepEqual(web.TLSSecretNames, []string{"shop-tls"}) ||
		!reflect.DeepEqual(web.Hostnames, []string{"shop.example.test", "tls.example.test"}) {
		t.Errorf("ingress = %+v", web)
	}
	if want := []kuberneteslive.IngressPathSummary{{Host: "shop.example.test", Path: "/", PathType: "Prefix", BackendService: "web", BackendPort: "80"}}; !reflect.DeepEqual(web.Paths, want) {
		t.Errorf("paths = %+v, want %+v", web.Paths, want)
	}
	if byName["legacy"].IngressClass != "nginx" {
		t.Errorf("legacy ingress class = %q, want the annotation fallback", byName["legacy"].IngressClass)
	}
	if byName["blank"].IngressClass != "traefik" {
		t.Errorf("whitespace ingressClassName = %q, want the annotation fallback", byName["blank"].IngressClass)
	}
}

// TestAdapterNeverTouchesTheSecretsAPI proves the RBAC invariant at runtime:
// with a Secret in the store, calling every list method records no action
// against the secrets resource.
func TestAdapterNeverTouchesTheSecretsAPI(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: "shop", Name: "db-creds"}, Data: map[string][]byte{"p": []byte("CANARY_SECRET_VALUE_DO_NOT_LEAK")}},
		enrichedPod(),
	)
	client.PrependReactor("*", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		t.Errorf("adapter called %s on secrets", action.GetVerb())
		return true, nil, nil
	})
	adapter := NewAdapter(client)
	ctx := context.Background()
	var _ kuberneteslive.Client = adapter
	calls := []func() error{
		func() error { _, err := adapter.ListNamespaces(ctx); return err },
		func() error { _, err := adapter.ListPods(ctx); return err },
		func() error { _, err := adapter.ListDeployments(ctx); return err },
		func() error { _, err := adapter.ListReplicaSets(ctx); return err },
		func() error { _, err := adapter.ListStatefulSets(ctx); return err },
		func() error { _, err := adapter.ListDaemonSets(ctx); return err },
		func() error { _, err := adapter.ListJobs(ctx); return err },
		func() error { _, err := adapter.ListCronJobs(ctx); return err },
		func() error { _, err := adapter.ListServices(ctx); return err },
		func() error { _, err := adapter.ListIngresses(ctx); return err },
		func() error { _, err := adapter.ListServiceAccounts(ctx); return err },
		func() error { _, err := adapter.ListRoles(ctx); return err },
		func() error { _, err := adapter.ListClusterRoles(ctx); return err },
		func() error { _, err := adapter.ListRoleBindings(ctx); return err },
		func() error { _, err := adapter.ListClusterRoleBindings(ctx); return err },
	}
	for _, call := range coreFamilyCalls(adapter) {
		call := call
		calls = append(calls, func() error { _, _, err := call(ctx); return err })
	}
	for _, call := range calls {
		if err := call(); err != nil {
			t.Fatalf("list error = %v", err)
		}
	}
	for _, action := range client.Actions() {
		if strings.EqualFold(action.GetResource().Resource, "secrets") {
			t.Fatalf("recorded a %s on secrets", action.GetVerb())
		}
	}
	if len(client.Actions()) != len(calls) {
		t.Fatalf("actions = %d, want one list per family (%d)", len(client.Actions()), len(calls))
	}
}
