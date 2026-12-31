// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"reflect"
	"strings"
	"testing"
	"time"
)

// coreObjectsClient is a fake cluster carrying one object of every core object
// family plus a Pod, a Deployment, and an Ingress that reference Secrets.
func coreObjectsClient() *fakeClient {
	replicas := int32(2)
	minReplicas := int32(1)
	immutable := true
	return &fakeClient{
		namespaces: ListResult[ObjectMeta]{Items: []ObjectMeta{{Version: "v1", Resource: "namespaces", Name: "shop", UID: "uid-ns"}}},
		services: ListResult[ServiceObject]{Items: []ServiceObject{{
			Meta:                  ObjectMeta{Version: "v1", Resource: "services", Namespace: "shop", Name: "web", UID: "uid-svc", Labels: map[string]string{"app": "web"}},
			Selector:              map[string]string{"app": "web"},
			Type:                  "LoadBalancer",
			ClusterIP:             "10.0.0.10",
			Ports:                 []ServicePortSummary{{Name: "http", Protocol: "TCP", Port: 80, TargetPort: "http", NodePort: 30080}},
			LoadBalancerIngresses: []string{"b.elb.example.test", "a.elb.example.test", "a.elb.example.test"},
			Annotations: map[string]string{
				"service.beta.kubernetes.io/aws-load-balancer-type": "nlb",
				"kubectl.kubernetes.io/last-applied-configuration":  "{}",
			},
		}}},
		deployments: ListResult[WorkloadObject]{Items: []WorkloadObject{{
			Meta:            ObjectMeta{APIGroup: "apps", Version: "v1", Resource: "deployments", Namespace: "shop", Name: "web", UID: "uid-deploy"},
			Selector:        map[string]string{"app": "web"},
			Containers:      []ContainerSummary{{Name: "app", Image: "ghcr.io/shop/web:1"}},
			DesiredReplicas: &replicas,
			SecretRefs:      []string{"db-creds", "pull-secret"},
		}}},
		pods: ListResult[WorkloadObject]{Items: []WorkloadObject{{
			Meta:       ObjectMeta{Version: "v1", Resource: "pods", Namespace: "shop", Name: "web-1", UID: "uid-pod", Labels: map[string]string{"app": "web"}},
			Containers: []ContainerSummary{{Name: "app", Image: "ghcr.io/shop/web:1", CPURequest: "250m", MemoryLimit: "512Mi"}},
			NodeName:   "node-a",
			SecretRefs: []string{"db-creds", "db-creds"},
			PVCRefs:    []string{"data"},
			Conditions: []ConditionSummary{{Type: "Ready", Status: "True"}},
		}}},
		ingresses: ListResult[IngressObject]{Items: []IngressObject{{
			Meta:            ObjectMeta{APIGroup: "networking.k8s.io", Version: "v1", Resource: "ingresses", Namespace: "shop", Name: "web", UID: "uid-ing"},
			BackendServices: []string{"web"},
			IngressClass:    "alb",
			Hostnames:       []string{"shop.example.test", "shop.example.test"},
			Paths: []IngressPathSummary{
				{Host: "shop.example.test", Path: "/z", PathType: "Prefix", BackendService: "web", BackendPort: "80"},
				{Host: "shop.example.test", Path: "/a", PathType: "Prefix", BackendService: "web", BackendPort: "http"},
			},
			TLSSecretNames: []string{"shop-tls"},
			Annotations:    map[string]string{"alb.ingress.kubernetes.io/scheme": "internet-facing", "nginx.ingress.kubernetes.io/rewrite": "x"},
		}}},
		nodes: ListResult[NodeObject]{Items: []NodeObject{{
			Meta: ObjectMeta{Version: "v1", Resource: "nodes", Name: "node-a", UID: "uid-node", Labels: map[string]string{
				"beta.kubernetes.io/instance-type": "m5.large",
				"topology.kubernetes.io/zone":      "us-east-1a",
				"topology.kubernetes.io/region":    "us-east-1",
				"karpenter.sh/nodepool":            "general",
			}},
			ProviderID:     "aws:///us-east-1a/i-0abc",
			KubeletVersion: "v1.31.2",
			Conditions:     []ConditionSummary{{Type: "Ready", Status: "False", Reason: "KubeletNotReady"}, {Type: "DiskPressure", Status: "False"}},
		}}},
		pvcs: ListResult[PersistentVolumeClaimObject]{Items: []PersistentVolumeClaimObject{{
			Meta:         ObjectMeta{Version: "v1", Resource: "persistentvolumeclaims", Namespace: "shop", Name: "data", UID: "uid-pvc"},
			StorageClass: "gp3", VolumeName: "pv-1", Phase: "Bound", AccessModes: []string{"ReadWriteOnce"},
			RequestedStorage: "10Gi", CapacityStorage: "10Gi",
		}}},
		pvs: ListResult[PersistentVolumeObject]{Items: []PersistentVolumeObject{{
			Meta:         ObjectMeta{Version: "v1", Resource: "persistentvolumes", Name: "pv-1", UID: "uid-pv"},
			StorageClass: "gp3", Phase: "Bound", ReclaimPolicy: "Delete", CapacityStorage: "10Gi",
			AccessModes: []string{"ReadWriteOnce"}, ClaimNamespace: "shop", ClaimName: "data",
			CSIDriver: "ebs.csi.aws.com", CSIVolumeHandle: "vol-0abc",
		}}},
		configMaps: ListResult[ConfigMapObject]{Items: []ConfigMapObject{{
			Meta:     ObjectMeta{Version: "v1", Resource: "configmaps", Namespace: "shop", Name: "web-config", UID: "uid-cm"},
			DataKeys: []string{"b.yaml", "a.yaml"}, BinaryDataKeys: []string{"logo.png"}, Immutable: &immutable,
		}}},
		networkPolicies: ListResult[NetworkPolicyObject]{Items: []NetworkPolicyObject{{
			Meta:        ObjectMeta{APIGroup: "networking.k8s.io", Version: "v1", Resource: "networkpolicies", Namespace: "shop", Name: "deny", UID: "uid-np"},
			PodSelector: map[string]string{"app": "web"}, PolicyTypes: []string{"Ingress", "Egress"}, IngressRuleCount: 2,
		}}},
		hpas: ListResult[HPAObject]{Items: []HPAObject{{
			Meta:            ObjectMeta{APIGroup: "autoscaling", Version: "v2", Resource: "horizontalpodautoscalers", Namespace: "shop", Name: "web", UID: "uid-hpa"},
			ScaleTargetKind: "Deployment", ScaleTargetName: "web", ScaleTargetAPIVersion: "apps/v1",
			MinReplicas: &minReplicas, MaxReplicas: 5, CurrentReplicas: 2, DesiredReplicas: 3,
		}}},
		pdbs: ListResult[PDBObject]{Items: []PDBObject{{
			Meta:     ObjectMeta{APIGroup: "policy", Version: "v1", Resource: "poddisruptionbudgets", Namespace: "shop", Name: "web", UID: "uid-pdb"},
			Selector: map[string]string{"app": "web"}, MinAvailable: "50%", CurrentHealthy: 2, DesiredHealthy: 1, DisruptionsAllowed: 1, ExpectedPods: 2,
		}}},
		optional: optionalResourcesFixture(),
	}
}

// collectCore collects one snapshot from client at a fixed instant.
func collectCore(t *testing.T, client Client) CollectedSnapshot {
	t.Helper()
	return collectOnce(t, client, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 3)
}

// onlyPayload returns the payload of the single envelope of kind, as JSON
// round-tripped generic data so assertions see wire values.
func onlyPayload(t *testing.T, envelopes []Envelope, kind string) map[string]any {
	t.Helper()
	matches := envelopesOfKind(envelopes, kind)
	if len(matches) != 1 {
		t.Fatalf("%s facts = %d, want 1", kind, len(matches))
	}
	raw, err := json.Marshal(matches[0].Payload)
	if err != nil {
		t.Fatalf("marshal %s: %v", kind, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", kind, err)
	}
	return out
}

func wantField(t *testing.T, payload map[string]any, key string, want any) {
	t.Helper()
	wantRaw, _ := json.Marshal(want)
	gotRaw, _ := json.Marshal(payload[key])
	if string(gotRaw) != string(wantRaw) {
		t.Errorf("%s = %s, want %s", key, gotRaw, wantRaw)
	}
}

func TestCoreObjectFactsCarryMappedFields(t *testing.T) {
	t.Parallel()

	envelopes := collectCore(t, coreObjectsClient()).Envelopes

	svc := onlyPayload(t, envelopes, KubernetesServiceFactKind)
	wantField(t, svc, "type", "LoadBalancer")
	wantField(t, svc, "cluster_ip", "10.0.0.10")
	wantField(t, svc, "load_balancer_ingresses", []string{"a.elb.example.test", "b.elb.example.test"})
	wantField(t, svc, "ports", []map[string]any{{"name": "http", "protocol": "TCP", "port": 80, "target_port": "http", "node_port": 30080}})
	wantField(t, svc, "annotations", map[string]string{"service.beta.kubernetes.io/aws-load-balancer-type": "nlb"})

	ing := onlyPayload(t, envelopes, KubernetesIngressFactKind)
	wantField(t, ing, "ingress_class", "alb")
	wantField(t, ing, "hostnames", []string{"shop.example.test"})
	wantField(t, ing, "tls_secret_names", []string{"shop-tls"})
	wantField(t, ing, "annotations", map[string]string{"alb.ingress.kubernetes.io/scheme": "internet-facing"})
	paths, _ := ing["paths"].([]any)
	if len(paths) != 2 || paths[0].(map[string]any)["path"] != "/a" {
		t.Errorf("paths = %v, want 2 sorted by path", ing["paths"])
	}

	node := onlyPayload(t, envelopes, KubernetesNodeFactKind)
	wantField(t, node, "instance_type", "m5.large")
	wantField(t, node, "zone", "us-east-1a")
	wantField(t, node, "region", "us-east-1")
	wantField(t, node, "nodegroup", "general")
	wantField(t, node, "ready", false)
	wantField(t, node, "unschedulable", false)
	wantField(t, node, "provider_id", "aws:///us-east-1a/i-0abc")
	wantField(t, node, "conditions", []map[string]any{{"type": "DiskPressure", "status": "False"}, {"type": "Ready", "status": "False", "reason": "KubeletNotReady"}})
	if _, ok := node["namespace"]; ok {
		t.Error("cluster-scoped node payload carries a namespace")
	}

	pvc := onlyPayload(t, envelopes, KubernetesPersistentVolumeClaimFactKind)
	wantField(t, pvc, "requested_storage", "10Gi")
	wantField(t, pvc, "volume_name", "pv-1")
	pv := onlyPayload(t, envelopes, KubernetesPersistentVolumeFactKind)
	wantField(t, pv, "csi_volume_handle", "vol-0abc")
	wantField(t, pv, "claim_name", "data")
	cm := onlyPayload(t, envelopes, KubernetesConfigMapMetadataFactKind)
	wantField(t, cm, "data_keys", []string{"a.yaml", "b.yaml"})
	wantField(t, cm, "binary_data_keys", []string{"logo.png"})
	wantField(t, cm, "immutable", true)
	np := onlyPayload(t, envelopes, KubernetesNetworkPolicyFactKind)
	wantField(t, np, "policy_types", []string{"Egress", "Ingress"})
	wantField(t, np, "ingress_rule_count", 2)
	wantField(t, np, "egress_rule_count", 0)
	hpa := onlyPayload(t, envelopes, KubernetesHPAFactKind)
	wantField(t, hpa, "scale_target_name", "web")
	wantField(t, hpa, "desired_replicas", 3)
	pdb := onlyPayload(t, envelopes, KubernetesPDBFactKind)
	wantField(t, pdb, "min_available", "50%")
	wantField(t, pdb, "expected_pods", 2)

	pod := onlyPodTemplate(t, envelopes, "web-1")
	wantField(t, pod, "node_name", "node-a")
	wantField(t, pod, "secret_refs", []string{"db-creds"})
	wantField(t, pod, "pvc_refs", []string{"data"})
	wantField(t, pod, "conditions", []map[string]any{{"type": "Ready", "status": "True"}})

	for _, kind := range KubernetesObjectFactKinds() {
		for _, envelope := range envelopesOfKind(envelopes, kind) {
			if envelope.SchemaVersion != KubernetesObjectSchemaVersion {
				t.Errorf("%s schema_version = %q", kind, envelope.SchemaVersion)
			}
			if envelope.StableFactKey != envelope.Payload["object_id"] {
				t.Errorf("%s stable key %q != object_id %v", kind, envelope.StableFactKey, envelope.Payload["object_id"])
			}
		}
	}
}

// onlyPodTemplate returns the wire payload of the pod_template named name.
func onlyPodTemplate(t *testing.T, envelopes []Envelope, name string) map[string]any {
	t.Helper()
	for _, envelope := range envelopesOfKind(envelopes, KubernetesPodTemplateFactKind) {
		if envelope.Payload["name"] == name {
			return onlyPayload(t, []Envelope{envelope}, KubernetesPodTemplateFactKind)
		}
	}
	t.Fatalf("no pod_template named %q", name)
	return nil
}

func TestAnnotationAllowlistsAreExactAndDropSensitiveKeys(t *testing.T) {
	t.Parallel()

	input := map[string]string{
		"service.beta.kubernetes.io/aws-load-balancer-scheme": "internal",
		"external-dns.alpha.kubernetes.io/hostname":           "a.example.test",
		"argocd.argoproj.io/tracking-id":                      "app:v1/Service:shop/web",
		"app.kubernetes.io/name":                              "web",
		"app.kubernetes.io/":                                  "bare-prefix",
		"app.kubernetes.io/secret-name":                       "sensitive-shaped",
		"kubectl.kubernetes.io/last-applied-configuration":    "{\"kind\":\"Secret\"}",
		"alb.ingress.kubernetes.io/scheme":                    "internet-facing",
		"cert-manager.io/cluster-issuer":                      "letsencrypt",
		"kubernetes.io/ingress.class":                         "alb",
		// Unlisted keys under formerly allowed prefixes must drop: the ALB
		// controller's auth-idp-oidc embeds a JSON clientSecret, and the other
		// keys show that no prefix is trusted wholesale.
		"alb.ingress.kubernetes.io/auth-idp-oidc":                                `{"clientSecret":"CANARY_SECRET_VALUE_DO_NOT_LEAK"}`,
		"alb.ingress.kubernetes.io/actions.redirect":                             "{}",
		"app.kubernetes.io/component":                                            "frontend",
		"service.beta.kubernetes.io/aws-load-balancer-access-log-s3-bucket-name": "logs",
	}
	gotService := FilterServiceAnnotations(input)
	wantService := map[string]string{
		"service.beta.kubernetes.io/aws-load-balancer-scheme": "internal",
		"external-dns.alpha.kubernetes.io/hostname":           "a.example.test",
		"argocd.argoproj.io/tracking-id":                      "app:v1/Service:shop/web",
		"app.kubernetes.io/name":                              "web",
	}
	if !reflect.DeepEqual(gotService, wantService) {
		t.Errorf("service annotations = %v, want %v", gotService, wantService)
	}
	gotIngress := FilterIngressAnnotations(input)
	wantIngress := map[string]string{
		"alb.ingress.kubernetes.io/scheme":          "internet-facing",
		"cert-manager.io/cluster-issuer":            "letsencrypt",
		"kubernetes.io/ingress.class":               "alb",
		"external-dns.alpha.kubernetes.io/hostname": "a.example.test",
		"argocd.argoproj.io/tracking-id":            "app:v1/Service:shop/web",
		"app.kubernetes.io/name":                    "web",
	}
	if !reflect.DeepEqual(gotIngress, wantIngress) {
		t.Errorf("ingress annotations = %v, want %v", gotIngress, wantIngress)
	}
	if FilterServiceAnnotations(map[string]string{"foo": "bar"}) != nil {
		t.Error("no allowlisted key must yield nil, not an empty map")
	}
}

// TestPodTemplate14FieldsAreAbsentWhenUnobserved proves the 1.4.0 bump is
// additive: an observation without the new fields encodes no new key.
func TestPodTemplate14FieldsAreAbsentWhenUnobserved(t *testing.T) {
	t.Parallel()

	envelope, err := NewPodTemplateEnvelope(PodTemplateObservation{
		Identity:     portedSampleIdentity(),
		Containers:   []ContainerSummary{{Name: "app", Image: "img:1"}},
		GenerationID: "gen", CollectorInstanceID: "inst",
	})
	if err != nil {
		t.Fatalf("NewPodTemplateEnvelope() error = %v", err)
	}
	raw, _ := json.Marshal(envelope.Payload)
	for _, key := range []string{
		"node_name", "secret_refs", "configmap_refs", "pvc_refs", "security_context",
		"restart_count", "conditions", "cpu_request", "cpu_limit", "memory_request", "memory_limit",
	} {
		if strings.Contains(string(raw), `"`+key+`"`) {
			t.Errorf("unobserved pod_template encodes %q: %s", key, raw)
		}
	}
	if envelope.SchemaVersion != "1.4.0" {
		t.Fatalf("SchemaVersion = %q, want 1.4.0", envelope.SchemaVersion)
	}
}

func TestPodTemplate14FieldsEncodeSortedMetadata(t *testing.T) {
	t.Parallel()

	runAsUser := int64(1000)
	privileged := false
	restarts := int32(4)
	envelope, err := NewPodTemplateEnvelope(PodTemplateObservation{
		Identity: portedSampleIdentity(),
		Containers: []ContainerSummary{{
			Name: "app", Image: "img:1", CPURequest: "250m", CPULimit: "1", MemoryRequest: "128Mi", MemoryLimit: "512Mi",
			SecurityContext: &ContainerSecurityContext{Privileged: &privileged, DroppedCapabilities: []string{"NET_RAW", "ALL"}},
			RestartCount:    &restarts,
		}},
		NodeName:        "node-a",
		SecretRefs:      []string{"b", "a", "b"},
		ConfigMapRefs:   []string{"cfg"},
		SecurityContext: &PodSecurityContext{RunAsUser: &runAsUser, HostNetwork: true},
		RestartCount:    &restarts,
		Conditions:      []ConditionSummary{{Type: "Ready", Status: "False", Reason: "ContainersNotReady"}},
		GenerationID:    "gen", CollectorInstanceID: "inst",
	})
	if err != nil {
		t.Fatalf("NewPodTemplateEnvelope() error = %v", err)
	}
	payload := onlyPayload(t, []Envelope{envelope}, KubernetesPodTemplateFactKind)
	wantField(t, payload, "secret_refs", []string{"a", "b"})
	wantField(t, payload, "configmap_refs", []string{"cfg"})
	wantField(t, payload, "restart_count", 4)
	wantField(t, payload, "security_context", map[string]any{"run_as_user": 1000, "host_network": true, "host_pid": false, "host_ipc": false})
	container := payload["containers"].([]any)[0].(map[string]any)
	wantField(t, container, "cpu_request", "250m")
	wantField(t, container, "memory_limit", "512Mi")
	wantField(t, container, "restart_count", 4)
	wantField(t, container, "security_context", map[string]any{"privileged": false, "dropped_capabilities": []string{"ALL", "NET_RAW"}})
}

func TestCoreObjectFamiliesDegradeToScopedPartialWarnings(t *testing.T) {
	t.Parallel()

	client := coreObjectsClient()
	client.nodes = ListResult[NodeObject]{Partial: true, Reason: WarningForbiddenResource}
	client.hpas = ListResult[HPAObject]{Partial: true, Reason: WarningResourceUnavailable}
	snapshot := collectCore(t, client)
	if !snapshot.Partial {
		t.Fatal("Partial = false, want a partial generation")
	}
	assertFreshnessHintFormat(t, snapshot.Generation.FreshnessHint, "partial")
	got := map[string]string{}
	for _, envelope := range envelopesOfKind(snapshot.Envelopes, KubernetesWarningFactKind) {
		scope, _ := envelope.Payload["resource_scope"].(string)
		got[scope], _ = envelope.Payload["reason"].(string)
	}
	if got[ResourceScopeNodes] != WarningForbiddenResource || got[ResourceScopeHorizontalPodAutoscalers] != WarningResourceUnavailable {
		t.Fatalf("warnings by scope = %v", got)
	}
	if n := len(envelopesOfKind(snapshot.Envelopes, KubernetesPDBFactKind)); n != 1 {
		t.Fatalf("pdb facts = %d, want the rest of the snapshot to commit", n)
	}
}

func TestFreshnessHintCoversCoreObjectKinds(t *testing.T) {
	t.Parallel()

	base := collectCore(t, coreObjectsClient()).Generation.FreshnessHint
	if again := collectCore(t, coreObjectsClient()).Generation.FreshnessHint; again != base {
		t.Fatalf("identical snapshots digest differently: %s vs %s", base, again)
	}
	later := collectOnce(t, coreObjectsClient(), time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC), 99).Generation.FreshnessHint
	if later != base {
		t.Fatalf("observation time or fencing changed the digest: %s vs %s", base, later)
	}
	for name, mutate := range map[string]func(*fakeClient){
		"node label":       func(c *fakeClient) { c.nodes.Items[0].Meta.Labels["topology.kubernetes.io/zone"] = "us-east-1b" },
		"configmap key":    func(c *fakeClient) { c.configMaps.Items[0].DataKeys = []string{"a.yaml"} },
		"pod secret ref":   func(c *fakeClient) { c.pods.Items[0].SecretRefs = []string{"other"} },
		"ingress tls":      func(c *fakeClient) { c.ingresses.Items[0].TLSSecretNames = nil },
		"service port":     func(c *fakeClient) { c.services.Items[0].Ports[0].Port = 8080 },
		"pdb health":       func(c *fakeClient) { c.pdbs.Items[0].CurrentHealthy = 1 },
		"hpa max":          func(c *fakeClient) { c.hpas.Items[0].MaxReplicas = 6 },
		"netpol rule":      func(c *fakeClient) { c.networkPolicies.Items[0].EgressRuleCount = 1 },
		"pv reclaim":       func(c *fakeClient) { c.pvs.Items[0].ReclaimPolicy = "Retain" },
		"pvc phase":        func(c *fakeClient) { c.pvcs.Items[0].Phase = "Pending" },
		"pod restart":      func(c *fakeClient) { c.pods.Items[0].RestartCount = int32Ptr(1) },
		"container memory": func(c *fakeClient) { c.pods.Items[0].Containers[0].MemoryLimit = "1Gi" },
	} {
		client := coreObjectsClient()
		mutate(client)
		if hint := collectCore(t, client).Generation.FreshnessHint; hint == base {
			t.Errorf("%s change left the digest unchanged", name)
		}
	}
}

// TestSnapshotLogCountsScopedWarnings pins the operator signal for a degraded
// core object family: the completion log line reports the in-band warning count.
func TestSnapshotLogCountsScopedWarnings(t *testing.T) {
	t.Parallel()

	client := coreObjectsClient()
	client.pdbs = ListResult[PDBObject]{Partial: true, Reason: WarningResourceUnavailable}
	var buf bytes.Buffer
	source := portedNewSource(client)
	source.Logger = slog.New(slog.NewJSONHandler(&buf, nil))
	if _, _, err := source.Next(context.Background()); err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	// The completion line is the last one; optional-CRD probe lines precede it.
	lines := bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n"))
	var line map[string]any
	if err := json.Unmarshal(lines[len(lines)-1], &line); err != nil {
		t.Fatalf("log line %q: %v", buf.String(), err)
	}
	// One kubernetes_live.warning plus one secrets_iam_coverage_warning.
	if line["warning_count"] != float64(2) || line["partial"] != true {
		t.Fatalf("log line = %v, want warning_count 2 and partial true", line)
	}
}
