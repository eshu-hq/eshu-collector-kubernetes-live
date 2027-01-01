// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

var httpConformanceObservedAt = time.Date(2026, time.October, 1, 12, 0, 0, 0, time.UTC)

func newKubernetesConformanceServer(t *testing.T) *httptest.Server {
	t.Helper()

	writeJSON := func(w http.ResponseWriter, body any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Fatalf("encode k8s api response: %v", err)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api":
			writeJSON(w, map[string]any{"kind": "APIVersions", "versions": []string{"v1"}})
		case "/api/v1":
			writeJSON(w, map[string]any{"kind": "APIResourceList", "groupVersion": "v1", "resources": []any{}})
		case "/apis":
			writeJSON(w, map[string]any{"kind": "APIGroupList", "apiVersion": "v1", "groups": []any{}})
		case "/api/v1/namespaces":
			writeJSON(w, map[string]any{
				"apiVersion": "v1", "kind": "NamespaceList",
				"items": []map[string]any{{
					"metadata": map[string]any{
						"name": "payments", "uid": "uid-ns-payments",
						"labels": map[string]string{"env": "prod"},
					},
					"status": map[string]any{"phase": "Active"},
				}},
			})
		case "/api/v1/pods":
			writeJSON(w, map[string]any{
				"apiVersion": "v1", "kind": "PodList",
				"items": []map[string]any{{
					"metadata": map[string]any{
						"namespace": "payments", "name": "checkout-abc", "uid": "uid-pod-1",
						"labels": map[string]string{"app": "checkout"},
						"ownerReferences": []map[string]any{{
							"apiVersion": "apps/v1", "kind": "ReplicaSet", "name": "checkout-rs", "uid": "uid-rs-1",
						}},
					},
					"spec": map[string]any{
						"serviceAccountName":           "checkout-sa",
						"automountServiceAccountToken": true,
						"nodeName":                     "node-a",
						"imagePullSecrets":             []map[string]any{{"name": "regcred"}},
						"volumes": []map[string]any{
							{"name": "db-secret", "secret": map[string]any{"secretName": "db-creds"}},
							{"name": "sa-token", "projected": map[string]any{
								"sources": []map[string]any{{"serviceAccountToken": map[string]any{"audience": "sts.amazonaws.com", "expirationSeconds": 3600}}},
							}},
						},
						"containers": []map[string]any{{
							"name":  "app",
							"image": "ghcr.io/acme/checkout:1.0.0",
							"ports": []map[string]any{{"containerPort": 8080}},
							"env": []map[string]any{
								{"name": "DB_PASSWORD", "valueFrom": map[string]any{"secretKeyRef": map[string]any{"name": "db-creds", "key": "password"}}},
							},
						}},
					},
					"status": map[string]any{
						"phase": "Running",
						"containerStatuses": []map[string]any{{
							"name": "app", "image": "ghcr.io/acme/checkout:1.0.0",
							"imageID": "ghcr.io/acme/checkout@sha256:1111111111111111111111111111111111111111111111111111111111111111",
						}},
					},
				}},
			})
		case "/apis/apps/v1/deployments":
			writeJSON(w, map[string]any{
				"apiVersion": "apps/v1", "kind": "DeploymentList",
				"items": []map[string]any{{
					"metadata": map[string]any{
						"namespace": "payments", "name": "checkout", "uid": "uid-dep-1",
						"labels": map[string]string{"app": "checkout"},
					},
					"spec": map[string]any{
						"replicas": 2,
						"selector": map[string]any{"matchLabels": map[string]string{"app": "checkout"}},
						"template": map[string]any{
							"spec": map[string]any{
								"serviceAccountName": "checkout-sa",
								"containers":         []map[string]any{{"name": "app", "image": "ghcr.io/acme/checkout:1.0.0"}},
							},
						},
					},
					"status": map[string]any{"readyReplicas": 2, "availableReplicas": 2},
				}},
			})
		case "/apis/apps/v1/replicasets":
			writeJSON(w, map[string]any{
				"apiVersion": "apps/v1", "kind": "ReplicaSetList",
				"items": []map[string]any{{
					"metadata": map[string]any{
						"namespace": "payments", "name": "checkout-rs", "uid": "uid-rs-1",
						"ownerReferences": []map[string]any{{
							"apiVersion": "apps/v1", "kind": "Deployment", "name": "checkout", "uid": "uid-dep-1",
						}},
					},
					"spec": map[string]any{
						"replicas": 2,
						"selector": map[string]any{"matchLabels": map[string]string{"app": "checkout"}},
						"template": map[string]any{
							"spec": map[string]any{
								"serviceAccountName": "checkout-sa",
								"containers":         []map[string]any{{"name": "app", "image": "ghcr.io/acme/checkout:1.0.0"}},
							},
						},
					},
				}},
			})
		case "/apis/apps/v1/statefulsets":
			writeJSON(w, map[string]any{"apiVersion": "apps/v1", "kind": "StatefulSetList", "items": []any{}})
		case "/apis/apps/v1/daemonsets":
			writeJSON(w, map[string]any{"apiVersion": "apps/v1", "kind": "DaemonSetList", "items": []any{}})
		case "/apis/batch/v1/jobs":
			writeJSON(w, map[string]any{"apiVersion": "batch/v1", "kind": "JobList", "items": []any{}})
		case "/apis/batch/v1/cronjobs":
			writeJSON(w, map[string]any{"apiVersion": "batch/v1", "kind": "CronJobList", "items": []any{}})
		case "/api/v1/services":
			writeJSON(w, map[string]any{
				"apiVersion": "v1", "kind": "ServiceList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-svc", "uid": "uid-svc-1"},
					"spec": map[string]any{
						"type":     "ClusterIP",
						"selector": map[string]string{"app": "checkout"},
						"ports":    []map[string]any{{"name": "http", "port": 80, "targetPort": 8080, "protocol": "TCP"}},
					},
				}},
			})
		case "/apis/networking.k8s.io/v1/ingresses":
			writeJSON(w, map[string]any{
				"apiVersion": "networking.k8s.io/v1", "kind": "IngressList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-ing", "uid": "uid-ing-1"},
					"spec": map[string]any{
						"rules": []map[string]any{{
							"host": "checkout.example.invalid",
							"http": map[string]any{
								"paths": []map[string]any{{
									"path": "/", "pathType": "Prefix",
									"backend": map[string]any{"service": map[string]any{"name": "checkout-svc", "port": map[string]any{"number": 80}}},
								}},
							},
						}},
					},
				}},
			})
		case "/api/v1/nodes":
			writeJSON(w, map[string]any{
				"apiVersion": "v1", "kind": "NodeList",
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "node-a", "uid": "uid-node-a", "labels": map[string]string{"topology.kubernetes.io/zone": "us-east-1a"}},
					"spec":     map[string]any{"providerID": "aws:///us-east-1a/i-0123456789abcdef0"},
					"status":   map[string]any{"nodeInfo": map[string]any{"kubeletVersion": "v1.31.0"}},
				}},
			})
		case "/api/v1/persistentvolumeclaims":
			writeJSON(w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeClaimList", "items": []any{}})
		case "/api/v1/persistentvolumes":
			writeJSON(w, map[string]any{"apiVersion": "v1", "kind": "PersistentVolumeList", "items": []any{}})
		case "/api/v1/configmaps":
			writeJSON(w, map[string]any{
				"apiVersion": "v1", "kind": "ConfigMapList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-cfg", "uid": "uid-cm-1"},
					"data":     map[string]string{"FEATURE_FLAG": "on"},
				}},
			})
		case "/apis/networking.k8s.io/v1/networkpolicies":
			writeJSON(w, map[string]any{"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicyList", "items": []any{}})
		case "/apis/autoscaling/v2/horizontalpodautoscalers":
			writeJSON(w, map[string]any{"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscalerList", "items": []any{}})
		case "/apis/policy/v1/poddisruptionbudgets":
			writeJSON(w, map[string]any{"apiVersion": "policy/v1", "kind": "PodDisruptionBudgetList", "items": []any{}})
		case "/api/v1/serviceaccounts":
			writeJSON(w, map[string]any{
				"apiVersion": "v1", "kind": "ServiceAccountList",
				"items": []map[string]any{{
					"metadata": map[string]any{
						"namespace": "payments", "name": "checkout-sa", "uid": "uid-sa-1",
						"annotations": map[string]string{
							"eks.amazonaws.com/role-arn":               "arn:aws:iam::123456789012:role/checkout",
							"iam.gke.io/gcp-service-account":           "checkout@demo-proj.iam.gserviceaccount.com",
							"eks.amazonaws.com/sts-regional-endpoints": "true",
						},
					},
					"automountServiceAccountToken": true,
					"secrets":                      []map[string]any{{"name": "legacy-token"}},
					"imagePullSecrets":             []map[string]any{{"name": "regcred"}},
				}},
			})
		case "/apis/rbac.authorization.k8s.io/v1/roles":
			writeJSON(w, map[string]any{
				"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-reader", "uid": "uid-role-1"},
					"rules":    []map[string]any{{"apiGroups": []string{""}, "resources": []string{"configmaps"}, "verbs": []string{"get", "list"}}},
				}},
			})
		case "/apis/rbac.authorization.k8s.io/v1/clusterroles":
			writeJSON(w, map[string]any{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRoleList", "items": []any{}})
		case "/apis/rbac.authorization.k8s.io/v1/rolebindings":
			writeJSON(w, map[string]any{
				"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "RoleBindingList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-read-binding", "uid": "uid-rb-1"},
					"roleRef":  map[string]any{"apiGroup": "rbac.authorization.k8s.io", "kind": "Role", "name": "checkout-reader"},
					"subjects": []map[string]any{{"kind": "ServiceAccount", "namespace": "payments", "name": "checkout-sa"}},
				}},
			})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			writeJSON(w, map[string]any{"apiVersion": "rbac.authorization.k8s.io/v1", "kind": "ClusterRoleBindingList", "items": []any{}})
		default:
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404}`))
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func collectHTTPConformanceResult(t *testing.T) sdk.Result {
	t.Helper()

	srv := newKubernetesConformanceServer(t)
	restCfg := &rest.Config{
		Host:          srv.URL,
		ContentConfig: rest.ContentConfig{ContentType: "application/json"},
	}
	clientset, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		t.Fatalf("kubernetes.NewForConfig() error = %v", err)
	}
	dynamicClient, err := dynamic.NewForConfig(restCfg)
	if err != nil {
		t.Fatalf("dynamic.NewForConfig() error = %v", err)
	}
	adapter := NewAdapter(clientset, WithDynamicClient(dynamicClient))
	var logBuf bytes.Buffer
	handler := kubelive.Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return adapter, nil
		}),
		Now: func() time.Time { return httpConformanceObservedAt },
		Log: &logBuf,
	}
	scopeID, err := kuberneteslive.ClusterScopeID("http-conformance")
	if err != nil {
		t.Fatalf("ClusterScopeID() error = %v", err)
	}
	claim := sdk.Claim{
		ComponentID:   kubelive.ComponentID,
		InstanceID:    "k8s-http-conformance",
		CollectorKind: kubelive.CollectorKind,
		SourceSystem:  kubelive.SourceSystem,
		Scope:         sdk.Scope{ID: scopeID, Kind: "cluster"},
		SourceRunID:   "run-http-1",
		GenerationID:  "gen-http-1",
		WorkItemID:    "work-http-1",
		FencingToken:  "1",
		Attempt:       1,
		Deadline:      httpConformanceObservedAt.Add(time.Hour),
		ConfigHandle:  "config:http-conformance",
	}
	result, err := handler.Handle(context.Background(), kubelive.Request{
		ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
		Claim:           claim,
		Contract:        kubelive.Contract(),
		Config: map[string]any{
			"cluster_id":        "http-conformance",
			"source_uri":        "https://kubernetes.example.invalid",
			"gcp_workload_pool": "demo-proj.svc.id.goog",
		},
	})
	if err != nil {
		t.Fatalf("Handler.Handle() error = %v (logs: %s)", err, logBuf.String())
	}
	if result.State != sdk.ResultComplete {
		t.Fatalf("State = %q, statuses = %+v, logs = %s", result.State, result.Statuses, logBuf.String())
	}
	return result
}

// coreRegistryReducerPhase maps each Kubernetes live fact kind to its exact
// reducer_domain from eshu-hq/eshu specs/fact-kind-registry.v1.yaml
// (families.kubernetes_live -> kubernetes_correlation; families.secrets_iam ->
// secrets_iam_trust_chain; Refs eshu-hq/eshu#13817).
func coreRegistryReducerPhase(kind string) string {
	if strings.HasPrefix(kind, "kubernetes_live.") {
		return "kubernetes_correlation"
	}
	return "secrets_iam_trust_chain"
}

func loadCheckedInConformanceInputs(t *testing.T) (conformance.Manifest, *conformance.CoreFactContext, []string, map[string]json.RawMessage) {
	t.Helper()

	var manifest conformance.Manifest
	if err := yaml.Unmarshal(kubelive.ManifestYAML, &manifest); err != nil {
		t.Fatalf("yaml.Unmarshal(ManifestYAML) error = %v", err)
	}

	reserved := make([]string, 0, len(manifest.Spec.EmittedFacts))
	auths := make([]conformance.CoreFactAuthorization, 0, len(manifest.Spec.EmittedFacts))
	schemas := make(map[string]json.RawMessage, len(manifest.Spec.EmittedFacts))
	for _, family := range manifest.Spec.EmittedFacts {
		schema, ok := fixturepack.SchemaFor(family.Kind)
		if !ok {
			t.Fatalf("fixturepack missing schema for %q", family.Kind)
		}
		schemas[family.Kind] = schema
		reserved = append(reserved, family.Kind)
		auths = append(auths, conformance.CoreFactAuthorization{
			Kind:             family.Kind,
			Emissions:        []conformance.CoreFactEmission{{CollectorKind: kubelive.CollectorKind, SchemaVersions: family.SchemaVersions}},
			ReducerPhases:    []string{coreRegistryReducerPhase(family.Kind)},
			PayloadSchemaRef: family.PayloadSchemaRef,
		})
	}
	coreFacts := &conformance.CoreFactContext{
		ComponentID:      manifest.Metadata.ID,
		ComponentVersion: manifest.Metadata.Version,
		Facts:            auths,
	}
	return manifest, coreFacts, reserved, schemas
}

// TestClientGoHTTPAdapterPassesConformance proves real client-go HTTP
// collection against a deterministic local httptest Kubernetes API server
// passes full conformance.Run(ModeFixture) and fixturepack payload schemas
// against the checked-in manifest.yaml, including posture facts.
func TestClientGoHTTPAdapterPassesConformance(t *testing.T) {
	t.Parallel()

	first := collectHTTPConformanceResult(t)
	if first.State != sdk.ResultComplete {
		t.Fatalf("State = %q, statuses = %+v, want complete", first.State, first.Statuses)
	}
	repeat := collectHTTPConformanceResult(t)
	rawFirst, err := json.Marshal(first)
	if err != nil {
		t.Fatalf("marshal first result: %v", err)
	}
	rawRepeat, err := json.Marshal(repeat)
	if err != nil {
		t.Fatalf("marshal repeat result: %v", err)
	}
	if !bytes.Equal(rawFirst, rawRepeat) {
		t.Fatal("HTTP conformance fixture output is not deterministic across runs")
	}

	manifest, coreFacts, reserved, schemas := loadCheckedInConformanceInputs(t)
	report := conformance.Run(conformance.Request{
		Manifest:          manifest,
		Fixtures:          []sdk.Result{first},
		Mode:              conformance.ModeFixture,
		ReservedFactKinds: reserved,
		CoreFacts:         coreFacts,
		PayloadSchemas:    schemas,
	})
	if !report.OK() {
		t.Fatalf("conformance.Run findings = %#v, want passed", report.Findings)
	}

	seenKinds := make(map[string]bool)
	for _, fact := range first.Facts {
		seenKinds[fact.Kind] = true
	}
	for _, wantKind := range []string{
		kuberneteslive.KubernetesNamespaceFactKind,
		kuberneteslive.KubernetesPodTemplateFactKind,
		kuberneteslive.KubernetesRelationshipFactKind,
		kuberneteslive.KubernetesServiceFactKind,
		kuberneteslive.KubernetesIngressFactKind,
		kuberneteslive.KubernetesNodeFactKind,
		kuberneteslive.KubernetesConfigMapMetadataFactKind,
		kuberneteslive.KubernetesSecretMetadataFactKind,
		kuberneteslive.KubernetesServiceAccountFactKind,
		kuberneteslive.KubernetesRBACRoleFactKind,
		kuberneteslive.KubernetesRBACBindingFactKind,
		kuberneteslive.KubernetesWorkloadIdentityUseFactKind,
		kuberneteslive.KubernetesGCPWorkloadIdentityBindingFactKind,
		kuberneteslive.KubernetesServiceAccountTokenPostureFactKind,
		kuberneteslive.EKSIRSAAnnotationFactKind,
	} {
		if !seenKinds[wantKind] {
			t.Errorf("HTTP conformance fixture did not exercise fact kind %q", wantKind)
		}
	}

	// Negative proof: corrupting a typed field in a pod_template fact fails
	// conformance schema validation closed with payload_schema_invalid.
	broken := first
	broken.Facts = append([]sdk.Fact(nil), first.Facts...)
	mutated := false
	for i := range broken.Facts {
		if broken.Facts[i].Kind == kuberneteslive.KubernetesPodTemplateFactKind {
			brokenPayload := make(map[string]any, len(broken.Facts[i].Payload))
			for k, v := range broken.Facts[i].Payload {
				brokenPayload[k] = v
			}
			brokenPayload["cluster_id"] = 12345
			broken.Facts[i].Payload = brokenPayload
			mutated = true
			break
		}
	}
	if !mutated {
		t.Fatal("negative proof could not locate a pod_template fact")
	}
	badReport := conformance.Run(conformance.Request{
		Manifest:          manifest,
		Fixtures:          []sdk.Result{broken},
		Mode:              conformance.ModeFixture,
		ReservedFactKinds: reserved,
		CoreFacts:         coreFacts,
		PayloadSchemas:    schemas,
	})
	if badReport.OK() {
		t.Fatal("conformance.Run with invalid pod_template payload type passed, want failure")
	}
	sawSchemaErr := false
	for _, finding := range badReport.Findings {
		if finding.Code == conformance.FindingPayloadSchemaInvalid {
			sawSchemaErr = true
			break
		}
	}
	if !sawSchemaErr {
		t.Fatalf("badReport findings = %#v, want payload_schema_invalid", badReport.Findings)
	}
}
