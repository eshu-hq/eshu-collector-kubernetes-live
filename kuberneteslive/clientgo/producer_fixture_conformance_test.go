// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
)

const (
	producerFixtureRelPath     = "testdata/contract-fixture.json"
	producerFixtureFilePath    = "../../testdata/contract-fixture.json"
	producerFixturePinFilePath = "../../testdata/contract-fixture.pin.json"
)

func newProducerFixtureK8sServer(t *testing.T) *httptest.Server {
	t.Helper()

	base := newKubernetesConformanceServer(t)
	writeJSON := func(w http.ResponseWriter, body any) {
		w.Header().Set("Content-Type", "application/json")
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Fatalf("encode k8s producer fixture response: %v", err)
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/apis":
			writeJSON(w, map[string]any{
				"kind":       "APIGroupList",
				"apiVersion": "v1",
				"groups": []map[string]any{
					{"name": "gateway.networking.k8s.io", "versions": []map[string]any{{"groupVersion": "gateway.networking.k8s.io/v1", "version": "v1"}}},
					{"name": "argoproj.io", "versions": []map[string]any{{"groupVersion": "argoproj.io/v1alpha1", "version": "v1alpha1"}}},
				},
			})
		case "/apis/gateway.networking.k8s.io/v1":
			writeJSON(w, map[string]any{
				"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "gateway.networking.k8s.io/v1",
				"resources": []map[string]any{
					{"name": "gateways", "namespaced": true, "kind": "Gateway", "verbs": []string{"list"}},
					{"name": "httproutes", "namespaced": true, "kind": "HTTPRoute", "verbs": []string{"list"}},
				},
			})
		case "/apis/argoproj.io/v1alpha1":
			writeJSON(w, map[string]any{
				"kind": "APIResourceList", "apiVersion": "v1", "groupVersion": "argoproj.io/v1alpha1",
				"resources": []map[string]any{
					{"name": "applications", "namespaced": true, "kind": "Application", "verbs": []string{"list"}},
					{"name": "appprojects", "namespaced": true, "kind": "AppProject", "verbs": []string{"list"}},
				},
			})
		case "/api/v1/persistentvolumeclaims":
			writeJSON(w, map[string]any{
				"apiVersion": "v1", "kind": "PersistentVolumeClaimList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-data", "uid": "uid-pvc-1"},
					"spec": map[string]any{
						"storageClassName": "gp3", "volumeName": "pv-checkout-1",
						"accessModes": []string{"ReadWriteOnce"},
						"resources":   map[string]any{"requests": map[string]string{"storage": "10Gi"}},
					},
					"status": map[string]any{"phase": "Bound", "capacity": map[string]string{"storage": "10Gi"}},
				}},
			})
		case "/api/v1/persistentvolumes":
			writeJSON(w, map[string]any{
				"apiVersion": "v1", "kind": "PersistentVolumeList",
				"items": []map[string]any{{
					"metadata": map[string]any{"name": "pv-checkout-1", "uid": "uid-pv-1"},
					"spec": map[string]any{
						"storageClassName": "gp3", "persistentVolumeReclaimPolicy": "Retain",
						"accessModes": []string{"ReadWriteOnce"},
						"capacity":    map[string]string{"storage": "10Gi"},
						"claimRef":    map[string]any{"namespace": "payments", "name": "checkout-data"},
						"csi":         map[string]any{"driver": "ebs.csi.aws.com", "volumeHandle": "vol-0123456789abcdef0"},
					},
					"status": map[string]any{"phase": "Bound"},
				}},
			})
		case "/apis/networking.k8s.io/v1/networkpolicies":
			writeJSON(w, map[string]any{
				"apiVersion": "networking.k8s.io/v1", "kind": "NetworkPolicyList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-netpol", "uid": "uid-np-1"},
					"spec": map[string]any{
						"podSelector": map[string]any{"matchLabels": map[string]string{"app": "checkout"}},
						"policyTypes": []string{"Ingress"},
					},
				}},
			})
		case "/apis/autoscaling/v2/horizontalpodautoscalers":
			writeJSON(w, map[string]any{
				"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscalerList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-hpa", "uid": "uid-hpa-1"},
					"spec": map[string]any{
						"scaleTargetRef": map[string]any{"apiVersion": "apps/v1", "kind": "Deployment", "name": "checkout"},
						"minReplicas":    2, "maxReplicas": 6,
					},
					"status": map[string]any{"currentReplicas": 2, "desiredReplicas": 2},
				}},
			})
		case "/apis/policy/v1/poddisruptionbudgets":
			writeJSON(w, map[string]any{
				"apiVersion": "policy/v1", "kind": "PodDisruptionBudgetList",
				"items": []map[string]any{{
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-pdb", "uid": "uid-pdb-1"},
					"spec": map[string]any{
						"minAvailable": 1,
						"selector":     map[string]any{"matchLabels": map[string]string{"app": "checkout"}},
					},
				}},
			})
		case "/apis/gateway.networking.k8s.io/v1/gateways":
			writeJSON(w, map[string]any{
				"apiVersion": "gateway.networking.k8s.io/v1", "kind": "GatewayList",
				"items": []map[string]any{{
					"apiVersion": "gateway.networking.k8s.io/v1", "kind": "Gateway",
					"metadata": map[string]any{"namespace": "payments", "name": "edge-gw", "uid": "uid-gw-1"},
					"spec":     map[string]any{"gatewayClassName": "envoy"},
				}},
			})
		case "/apis/gateway.networking.k8s.io/v1/httproutes":
			writeJSON(w, map[string]any{
				"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRouteList",
				"items": []map[string]any{{
					"apiVersion": "gateway.networking.k8s.io/v1", "kind": "HTTPRoute",
					"metadata": map[string]any{"namespace": "payments", "name": "checkout-route", "uid": "uid-hr-1"},
					"spec": map[string]any{
						"parentRefs": []map[string]any{{"name": "edge-gw"}},
						"hostnames":  []string{"checkout.example.test"},
						"rules": []map[string]any{{
							"backendRefs": []map[string]any{{"name": "checkout-svc", "port": 80}},
						}},
					},
				}},
			})
		case "/apis/argoproj.io/v1alpha1/applications":
			writeJSON(w, map[string]any{
				"apiVersion": "argoproj.io/v1alpha1", "kind": "ApplicationList",
				"items": []map[string]any{{
					"apiVersion": "argoproj.io/v1alpha1", "kind": "Application",
					"metadata": map[string]any{"namespace": "argocd", "name": "checkout-app", "uid": "uid-app-1"},
					"spec": map[string]any{
						"project":     "payments-proj",
						"source":      map[string]any{"repoURL": "https://git.example.test/example-org/checkout.git", "path": "deploy", "targetRevision": "main"},
						"destination": map[string]any{"server": "https://kubernetes.example.test", "namespace": "payments", "name": "in-cluster"},
					},
					"status": map[string]any{"sync": map[string]any{"status": "Synced", "revision": "1111111111111111111111111111111111111111"}},
				}},
			})
		case "/apis/argoproj.io/v1alpha1/appprojects":
			writeJSON(w, map[string]any{
				"apiVersion": "argoproj.io/v1alpha1", "kind": "AppProjectList",
				"items": []map[string]any{{
					"apiVersion": "argoproj.io/v1alpha1", "kind": "AppProject",
					"metadata": map[string]any{"namespace": "argocd", "name": "payments-proj", "uid": "uid-proj-1"},
					"spec": map[string]any{
						"sourceRepos":  []string{"https://git.example.test/example-org/checkout.git"},
						"destinations": []map[string]any{{"namespace": "payments", "server": "https://kubernetes.example.test"}},
					},
				}},
			})
		case "/api/v1/serviceaccounts":
			// eshu-sdk/collector@v0.6.1-0.20261231031356-9fb3a9305f32
			// VerifyProducerFixture share-safety scrubbing only exempts
			// azure_tag_observation.tag_value_fingerprints and does not yet
			// exempt the Kubernetes fact-kind-scoped metadata keys admitted by
			// validateFactPayload (SA posture secret_ref_count/automount_token,
			// projected_service_account_token, external_secret remote_refs.secret_key,
			// pod_template secret_refs, secret_metadata secret_type). Omit
			// ServiceAccounts and secret references here so 19 kinds (16
			// kubernetes_live.* plus k8s_rbac_role, k8s_rbac_binding, and
			// secrets_iam_coverage_warning) verify cleanly; the remaining kinds
			// stay covered by TestClientGoHTTPAdapterPassesConformance and
			// TestExtractedPosturePayloadsMatchPackSchemas.
			writeJSON(w, map[string]any{"apiVersion": "v1", "kind": "ServiceAccountList", "items": []any{}})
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
						"nodeName": "node-a",
						"containers": []map[string]any{{
							"name":  "app",
							"image": "ghcr.io/acme/checkout:1.0.0",
							"ports": []map[string]any{{"containerPort": 8080}},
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
								"containers": []map[string]any{{"name": "app", "image": "ghcr.io/acme/checkout:1.0.0"}},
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
								"containers": []map[string]any{{"name": "app", "image": "ghcr.io/acme/checkout:1.0.0"}},
							},
						},
					},
				}},
			})
		case "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings":
			// Return 403 on clusterrolebindings so the producer fixture also
			// exercises kubernetes_live.warning and secrets_iam_coverage_warning.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"clusterrolebindings forbidden in fixture"}`))
		default:
			base.Config.Handler.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestProducerFixtureConformance(t *testing.T) {
	t.Parallel()

	srv := newProducerFixtureK8sServer(t)
	manifest, coreFacts, reserved, schemas := loadCheckedInConformanceInputs(t)
	contract := kubelive.Contract()
	scopeID, err := kuberneteslive.ClusterScopeID("http-conformance")
	if err != nil {
		t.Fatalf("ClusterScopeID() error = %v", err)
	}

	collect := func() (sdk.Result, error) {
		restCfg := &rest.Config{
			Host:          srv.URL,
			ContentConfig: rest.ContentConfig{ContentType: "application/json"},
		}
		clientset, err := kubernetes.NewForConfig(restCfg)
		if err != nil {
			return sdk.Result{}, err
		}
		dynamicClient, err := dynamic.NewForConfig(restCfg)
		if err != nil {
			return sdk.Result{}, err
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
		res, err := handler.Handle(context.Background(), kubelive.Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim,
			Contract:        contract,
			Config: map[string]any{
				"cluster_id":        "http-conformance",
				"source_uri":        "https://kubernetes-live.example.test",
				"gcp_workload_pool": "demo-proj.svc.id.goog",
			},
		})
		if err != nil {
			return sdk.Result{}, fmt.Errorf("Handler.Handle(): %w (logs: %s)", err, logBuf.String())
		}
		if res.State != sdk.ResultPartial && res.State != sdk.ResultComplete {
			return sdk.Result{}, fmt.Errorf("State = %q, statuses = %+v", res.State, res.Statuses)
		}
		for i := range res.Statuses {
			if res.Statuses[i].SourceLatencyMS < 0 {
				return sdk.Result{}, fmt.Errorf("statuses[%d].SourceLatencyMS = %d, want >= 0", i, res.Statuses[i].SourceLatencyMS)
			}
			res.Statuses[i].SourceLatencyMS = 0
		}
		return res, nil
	}

	opts := conformance.VerifyProducerFixtureOptions{
		ProducerFixtureOptions: conformance.ProducerFixtureOptions{
			PayloadSchemas:    schemas,
			Contract:          &contract,
			Manifest:          &manifest,
			CoreFacts:         coreFacts,
			ReservedFactKinds: reserved,
			HostRewrites: map[string]string{
				srv.URL:           "https://kubernetes-live.example.test",
				"example.invalid": "example.test",
			},
			EnforcePlaceholderHosts: true,
		},
		Collect: collect,
	}

	if os.Getenv("ESHU_UPDATE_PRODUCER_FIXTURE") == "1" {
		artifact, err := conformance.VerifyProducerFixture(opts)
		if err != nil {
			t.Fatalf("VerifyProducerFixture(update) error = %v", err)
		}
		writeProducerFixture(t, artifact)
		return
	}

	committedJSON, err := os.ReadFile(producerFixtureFilePath)
	if err != nil {
		t.Fatalf("read %s: %v (run with ESHU_UPDATE_PRODUCER_FIXTURE=1)", producerFixtureFilePath, err)
	}
	pinRaw, err := os.ReadFile(producerFixturePinFilePath)
	if err != nil {
		t.Fatalf("read %s: %v (run with ESHU_UPDATE_PRODUCER_FIXTURE=1)", producerFixturePinFilePath, err)
	}
	var pin conformance.ProducerFixturePin
	if err := json.Unmarshal(pinRaw, &pin); err != nil {
		t.Fatalf("decode %s: %v", producerFixturePinFilePath, err)
	}

	opts.CommittedJSON = committedJSON
	opts.CommittedSHA256 = pin.SHA256

	artifact, err := conformance.VerifyProducerFixture(opts)
	if err != nil {
		t.Fatalf("VerifyProducerFixture() error = %v", err)
	}

	if pin.SchemaVersion != conformance.ProducerFixturePinSchemaVersion {
		t.Fatalf("pin.SchemaVersion = %q, want %q", pin.SchemaVersion, conformance.ProducerFixturePinSchemaVersion)
	}
	if pin.FixturePath != producerFixtureRelPath {
		t.Fatalf("pin.FixturePath = %q, want %q", pin.FixturePath, producerFixtureRelPath)
	}
	if pin.FactCount != artifact.FactCount {
		t.Fatalf("pin.FactCount = %d, want %d", pin.FactCount, artifact.FactCount)
	}
	if !slices.Equal(pin.FactKinds, artifact.FactKinds) {
		t.Fatalf("pin.FactKinds = %v, want %v", pin.FactKinds, artifact.FactKinds)
	}
	if pin.SHA256 != artifact.SHA256 {
		t.Fatalf("pin.SHA256 = %q, want %q", pin.SHA256, artifact.SHA256)
	}
}

func writeProducerFixture(t *testing.T, artifact conformance.ProducerFixtureArtifact) {
	t.Helper()

	if err := os.MkdirAll(filepath.Dir(producerFixtureFilePath), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", filepath.Dir(producerFixtureFilePath), err)
	}
	if err := os.WriteFile(producerFixtureFilePath, artifact.CanonicalJSON, 0o644); err != nil {
		t.Fatalf("write %s: %v", producerFixtureFilePath, err)
	}
	pinBytes, err := json.MarshalIndent(artifact.Pin(producerFixtureRelPath), "", "  ")
	if err != nil {
		t.Fatalf("marshal pin: %v", err)
	}
	pinBytes = append(pinBytes, '\n')
	if err := os.WriteFile(producerFixturePinFilePath, pinBytes, 0o644); err != nil {
		t.Fatalf("write %s: %v", producerFixturePinFilePath, err)
	}
}
