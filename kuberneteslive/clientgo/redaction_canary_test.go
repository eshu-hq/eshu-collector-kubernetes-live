// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	policyv1 "k8s.io/api/policy/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	k8stypes "k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// canaryClaim is one hosted claim for the canary cluster.
func canaryClaim(t *testing.T) sdk.Claim {
	t.Helper()
	scopeID, err := kuberneteslive.ClusterScopeID("canary-cluster")
	if err != nil {
		t.Fatal(err)
	}
	return sdk.Claim{
		ComponentID: kubelive.ComponentID, InstanceID: "k8s-canary", CollectorKind: kubelive.CollectorKind,
		SourceSystem: kubelive.SourceSystem, Scope: sdk.Scope{ID: scopeID, Kind: "cluster"},
		SourceRunID: "run-1", GenerationID: "generation-canary-1", WorkItemID: "work-1", FencingToken: "7",
		Attempt: 1, Deadline: time.Now().Add(time.Hour).UTC(), ConfigHandle: "component-config:kubernetes-live",
	}
}

// canary is seeded into every value the collector must never emit.
const canary = "CANARY_SECRET_VALUE_DO_NOT_LEAK"

// canaryMeta carries the canary in annotations outside every allowlist,
// including the classic leak path last-applied-configuration.
func canaryMeta(namespace, name string) metav1.ObjectMeta {
	return metav1.ObjectMeta{
		Namespace: namespace, Name: name, UID: k8stypes.UID("uid-" + name),
		Annotations: map[string]string{
			"kubectl.kubernetes.io/last-applied-configuration": `{"kind":"Secret","data":{"p":"` + canary + `"}}`,
			"example.com/unlisted":                             canary,
			"app.kubernetes.io/token":                          canary,
			"alb.ingress.kubernetes.io/auth-idp-oidc":          `{"clientSecret":"` + canary + `"}`,
		},
		Labels: sensitiveShapedLabels(),
	}
}

// sensitiveShapedLabels returns ordinary Kubernetes, ESO, and CSI label keys
// that the SDK's key-name heuristic classifies as sensitive, next to one safe
// label. The collector must drop the sensitive-shaped keys instead of letting
// the result validator reject the whole cluster snapshot.
func sensitiveShapedLabels() map[string]string {
	return map[string]string{
		"app":                           "web",
		"app.kubernetes.io/name":        "web",
		"secrets-store.csi.k8s.io/used": "true",
		"reconcile.external-secrets.io/created-by": "eso",
		"example.com/token-rotation":               "weekly",
		// The SDK allowlists these exact names only for a bool or IMDSv2
		// mode value, so IsSensitiveKeyName reports them safe while the
		// result validator rejects any arbitrary label string under them.
		"env_from_secret":                     "yes",
		"bearer_token_authentication_enabled": "yes",
		"http_tokens":                         "sometimes",
		"imds_http_tokens":                    "banana",
	}
}

// valueBoundSafeKeys are the SDK redaction-safe names whose carve-out is
// bound to a non-string or enum value; no emitted label map may carry them.
var valueBoundSafeKeys = []string{
	"env_from_secret", "bearer_token_authentication_enabled", "http_tokens", "imds_http_tokens",
}

// canaryPodSpec references Secrets and ConfigMaps every supported way and
// carries the canary in a literal env value.
func canaryPodSpec() corev1.PodSpec {
	return corev1.PodSpec{
		ImagePullSecrets: []corev1.LocalObjectReference{{Name: "pull-secret"}},
		Containers: []corev1.Container{{
			Name: "app", Image: "ghcr.io/shop/web:1",
			Env: []corev1.EnvVar{
				{Name: "LITERAL", Value: canary},
				{Name: "DB", ValueFrom: &corev1.EnvVarSource{SecretKeyRef: &corev1.SecretKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "db-creds"}, Key: "password",
				}}},
			},
			EnvFrom: []corev1.EnvFromSource{{ConfigMapRef: &corev1.ConfigMapEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "web-config"}}}},
		}},
		Volumes: []corev1.Volume{{Name: "certs", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "tls-certs"}}}},
	}
}

// canaryCluster seeds one object of every listed family with the canary in
// every value that must stay out of facts.
func canaryCluster() []runtime.Object {
	// The selector also carries two value-bound SDK safe keys, with the same
	// values as the Pod labels so selector matching is unchanged.
	labels := map[string]string{"app": "web", "env_from_secret": "yes", "http_tokens": "sometimes"}
	pod := &corev1.Pod{ObjectMeta: canaryMeta("shop", "web-1"), Spec: canaryPodSpec(), Status: corev1.PodStatus{
		Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue, Message: canary}},
	}}
	deploy := &appsv1.Deployment{ObjectMeta: canaryMeta("shop", "web"), Spec: appsv1.DeploymentSpec{
		Selector: &metav1.LabelSelector{MatchLabels: labels},
		Template: corev1.PodTemplateSpec{Spec: canaryPodSpec()},
	}}
	maxReplicas := int32(3)
	return []runtime.Object{
		&corev1.Namespace{ObjectMeta: canaryMeta("", "shop")},
		pod, deploy,
		&corev1.Secret{
			ObjectMeta: canaryMeta("shop", "db-creds"), Type: corev1.SecretTypeOpaque,
			Data: map[string][]byte{"password": []byte(canary)}, StringData: map[string]string{"user": canary},
		},
		&corev1.ConfigMap{
			ObjectMeta: canaryMeta("shop", "web-config"),
			Data:       map[string]string{"settings.yaml": canary}, BinaryData: map[string][]byte{"blob": []byte(canary)},
		},
		&corev1.Service{ObjectMeta: canaryMeta("shop", "web"), Spec: corev1.ServiceSpec{Selector: labels, Ports: []corev1.ServicePort{{Port: 80}}}},
		&networkingv1.Ingress{ObjectMeta: canaryMeta("shop", "web"), Spec: networkingv1.IngressSpec{
			TLS: []networkingv1.IngressTLS{{Hosts: []string{"shop.example.test"}, SecretName: "shop-tls"}},
			Rules: []networkingv1.IngressRule{{Host: "shop.example.test", IngressRuleValue: networkingv1.IngressRuleValue{HTTP: &networkingv1.HTTPIngressRuleValue{
				Paths: []networkingv1.HTTPIngressPath{{Path: "/", Backend: networkingv1.IngressBackend{Service: &networkingv1.IngressServiceBackend{Name: "web"}}}},
			}}}},
		}},
		&corev1.Node{ObjectMeta: canaryMeta("", "node-a"), Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue, Message: canary}},
		}},
		&corev1.PersistentVolume{ObjectMeta: canaryMeta("", "pv-1")},
		&corev1.PersistentVolumeClaim{ObjectMeta: canaryMeta("shop", "data")},
		&networkingv1.NetworkPolicy{ObjectMeta: canaryMeta("shop", "deny")},
		&autoscalingv2.HorizontalPodAutoscaler{ObjectMeta: canaryMeta("shop", "web"), Spec: autoscalingv2.HorizontalPodAutoscalerSpec{MaxReplicas: maxReplicas}},
		&policyv1.PodDisruptionBudget{ObjectMeta: canaryMeta("shop", "web")},
	}
}

// TestRedactionCanaryNeverLeaks drives the real adapter over a fake cluster
// seeded with the canary and proves it reaches no fact payload, no
// serialized result, and no log line, while the result still validates
// against the contract and carries every core and optional object kind.
func TestRedactionCanaryNeverLeaks(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(canaryCluster()...)
	client.PrependReactor("*", "secrets", func(action k8stesting.Action) (bool, runtime.Object, error) {
		t.Errorf("collector called %s on secrets", action.GetVerb())
		return true, nil, nil
	})
	adapter, dynamicClient := canaryAdapter(t, client)
	var logs bytes.Buffer
	handler := kubelive.Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return adapter, nil
		}),
		Log: &logs,
	}
	result, err := handler.Handle(context.Background(), kubelive.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           canaryClaim(t),
		Contract:        kubelive.Contract(),
		Config:          map[string]any{"cluster_id": "canary-cluster", "source_uri": "https://kubernetes.default.svc"},
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, statuses %+v; want complete", result.State, result.Statuses)
	}
	kinds := map[string]int{}
	for _, fact := range result.Facts {
		kinds[fact.Kind]++
		raw, err := json.Marshal(fact.Payload)
		if err != nil {
			t.Fatalf("marshal %s payload: %v", fact.Kind, err)
		}
		if strings.Contains(string(raw), canary) {
			t.Errorf("%s payload leaks the canary: %s", fact.Kind, raw)
		}
	}
	for _, kind := range kuberneteslive.KubernetesObjectFactKinds() {
		if kinds[kind] == 0 {
			t.Errorf("result carries no %s fact; the canary must cover every core and optional object kind (got %v)", kind, kinds)
		}
	}
	assertCanaryRouteResolved(t, result.Facts)
	assertCanaryPlatformFacts(t, result.Facts)
	if kinds[kubelive.FactKindSecretMetadata] != 6 {
		t.Errorf("secret_metadata facts = %d, want 6 (db-creds, pull-secret, tls-certs, shop-tls, and the checkout-db and spc-tls external-secret targets)", kinds[kubelive.FactKindSecretMetadata])
	}
	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	for _, leak := range append([]string{canary, canaryToken, canaryQuery, "private_token", "secrets-store.csi.k8s.io/used", `"http_tokens"`}, platformLeakProbes...) {
		if strings.Contains(string(wire), leak) {
			t.Errorf("serialized result leaks %q", leak)
		}
	}
	for _, action := range dynamicClient.Actions() {
		if action.GetResource().Resource == "secrets" {
			t.Errorf("collector called %s on secrets through the dynamic client", action.GetVerb())
		}
	}
	if strings.Contains(logs.String(), canary) {
		t.Error("handler log leaks the canary")
	}
	report, err := sdk.NewValidator(kubelive.Contract()).ValidateResult(result)
	if err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
	if report.FactCount != len(result.Facts) {
		t.Fatalf("FactCount = %d, want %d", report.FactCount, len(result.Facts))
	}
}

// TestDegradedNewFamiliesStillValidateOnTheWire proves the rollout default:
// an identity without list on optional core families (Forbidden) or a cluster
// that does not serve one (NotFound) yields a partial result whose warning facts,
// including the posture coverage warnings markPartial also emits with the new
// resource scopes and the resource_unavailable reason, pass the contract
// validator and every pinned pack payload schema.
func TestDegradedNewFamiliesStillValidateOnTheWire(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(canaryCluster()...)
	for _, family := range []string{"nodes", "configmaps", "persistentvolumes"} {
		client.PrependReactor("list", family, func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: family}, "", errors.New("denied"))
		})
	}
	for _, family := range []string{"horizontalpodautoscalers", "poddisruptionbudgets"} {
		client.PrependReactor("list", family, func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: family}, "")
		})
	}
	handler := kubelive.Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return NewAdapter(client, WithDynamicClient(newOptionalDynamic())), nil
		}),
	}
	result, err := handler.Handle(context.Background(), kubelive.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           canaryClaim(t),
		Contract:        kubelive.Contract(),
		Config:          map[string]any{"cluster_id": "canary-cluster", "source_uri": "https://kubernetes.default.svc"},
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if result.State != sdk.ResultPartial {
		t.Fatalf("State = %q, statuses %+v; want partial", result.State, result.Statuses)
	}
	if _, err := sdk.NewValidator(kubelive.Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
	schemas := map[string]json.RawMessage{}
	warnings := map[string]int{}
	for _, fact := range result.Facts {
		payloadSchema, ok := fixturepack.SchemaFor(fact.Kind)
		if !ok {
			t.Fatalf("pinned fixture pack ships no schema for %q", fact.Kind)
		}
		schemas[fact.Kind] = payloadSchema
		if fact.Kind == kubelive.FactKindWarning || fact.Kind == kubelive.FactKindSecretsIAMCoverageWarning {
			warnings[fact.Kind]++
		}
	}
	if err := conformance.ValidatePayloadSchemas(schemas, result); err != nil {
		t.Fatalf("payload schemas: %v", err)
	}
	if warnings[kubelive.FactKindWarning] != 5 || warnings[kubelive.FactKindSecretsIAMCoverageWarning] != 5 {
		t.Fatalf("warnings = %v, want 5 scoped kubernetes_live.warning and 5 posture coverage warnings", warnings)
	}
}

// TestSensitiveShapedLabelsAreDroppedNotRejected proves a label key such as
// secrets-store.csi.k8s.io/used, which trips the SDK key-name heuristic, is
// dropped from every emitted label map while safe labels survive, so the
// result validator accepts the snapshot instead of rejecting the cluster.
func TestSensitiveShapedLabelsAreDroppedNotRejected(t *testing.T) {
	t.Parallel()

	handler := kubelive.Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return NewAdapter(fake.NewClientset(canaryCluster()...), WithDynamicClient(newOptionalDynamic())), nil
		}),
	}
	result, err := handler.Handle(context.Background(), kubelive.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           canaryClaim(t),
		Contract:        kubelive.Contract(),
		Config:          map[string]any{"cluster_id": "canary-cluster", "source_uri": "https://kubernetes.default.svc"},
	})
	if err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if _, err := sdk.NewValidator(kubelive.Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult() error = %v; sensitive-shaped label keys must be dropped, not fail the snapshot", err)
	}
	checked := map[string]int{}
	for _, fact := range result.Facts {
		switch fact.Kind {
		case kubelive.FactKindNode, kubelive.FactKindPodTemplate, kubelive.FactKindService,
			kubelive.FactKindConfigMapMetadata, kubelive.FactKindPersistentVolumeClaim:
		default:
			continue
		}
		labels, _ := fact.Payload["labels"].(map[string]string)
		if labels == nil {
			raw, _ := json.Marshal(fact.Payload["labels"])
			_ = json.Unmarshal(raw, &labels)
		}
		if labels["app.kubernetes.io/name"] != "web" {
			t.Errorf("%s labels = %v, want the safe app.kubernetes.io/name label kept", fact.Kind, labels)
		}
		for key := range labels {
			if sdk.IsSensitiveKeyName(key) {
				t.Errorf("%s labels carry sensitive-shaped key %q", fact.Kind, key)
			}
		}
		for _, key := range valueBoundSafeKeys {
			if _, leaked := labels[key]; leaked {
				t.Errorf("%s labels carry value-bound SDK safe key %q", fact.Kind, key)
			}
		}
		checked[fact.Kind]++
	}
	if len(checked) != 5 {
		t.Fatalf("checked kinds = %v, want node, pod_template, service, config_map, and pvc", checked)
	}
}

// assertCanaryRouteResolved proves the checkout gateway_route fact carries
// the class and listener TLS Secret name resolved from its parent Gateway
// through the dynamic client, and keeps the GAMMA Service parent's explicit
// empty group.
func assertCanaryRouteResolved(t *testing.T, facts []sdk.Fact) {
	t.Helper()
	for _, fact := range facts {
		if fact.Kind != kuberneteslive.KubernetesGatewayRouteFactKind {
			continue
		}
		raw, err := json.Marshal(fact.Payload)
		if err != nil {
			t.Fatalf("marshal gateway_route payload: %v", err)
		}
		var route struct {
			Name       string              `json:"name"`
			Class      string              `json:"gateway_class_name"`
			TLS        []string            `json:"tls_secret_names"`
			ParentRefs []map[string]string `json:"parent_refs"`
		}
		if err := json.Unmarshal(raw, &route); err != nil {
			t.Fatalf("decode gateway_route payload: %v", err)
		}
		if route.Name != "checkout" {
			continue
		}
		if route.Class != "istio" || len(route.TLS) != 1 || route.TLS[0] != "public-tls" {
			t.Fatalf("checkout route = class %q tls %v, want istio [public-tls]", route.Class, route.TLS)
		}
		for _, parent := range route.ParentRefs {
			if group, ok := parent["group"]; ok && group == "" && parent["kind"] == "Service" {
				return
			}
		}
		t.Fatalf("checkout route parent_refs = %v, want a Service parent with group \"\"", route.ParentRefs)
	}
	t.Fatal("no checkout gateway_route fact")
}
