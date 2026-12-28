// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
)

// optionalCanary is seeded into every credential position the optional CRD
// facts must never emit.
const optionalCanary = "CANARY_OPTIONAL_CRD"

// optionalLabels carries a safe label, a sensitive-shaped key, and value-bound
// SDK safe keys with values the validator would reject.
func optionalLabels() map[string]string {
	return map[string]string{
		"app":                           "checkout",
		"secrets-store.csi.k8s.io/used": "true",
		"http_tokens":                   "sometimes",
		"env_from_secret":               "yes",
	}
}

// optionalResourcesFixture is one cluster with every optional CRD family.
func optionalResourcesFixture() OptionalResources {
	weight := int32(80)
	port := int32(8080)
	return OptionalResources{
		ExternalSecrets: []ExternalSecretObject{
			{
				Meta:       ObjectMeta{APIGroup: "external-secrets.io", Version: "v1", Resource: "externalsecrets", Namespace: "shop", Name: "checkout-db", UID: "uid-es", Labels: optionalLabels()},
				SourceKind: "ExternalSecret", TargetSecretName: "checkout-db", SecretNames: []string{"checkout-db"},
				StoreName: "aws-sm", StoreKind: "ClusterSecretStore",
				RemoteRefs: []ExternalSecretRemoteRefSummary{
					{RemoteKey: "prod/checkout/db", Property: "password", SecretKey: "DB_PASSWORD", Version: "AWSCURRENT"},
					{RemoteKey: "prod/checkout/db", Property: "username", SecretKey: "DB_USER"},
					{RemoteKey: "prod/checkout/db", Property: "username", SecretKey: "DB_USER"},
				},
				RefreshInterval: "1h", SyncStatus: "SecretSynced",
			},
			{
				Meta:       ObjectMeta{APIGroup: "secrets-store.csi.x-k8s.io", Version: "v1", Resource: "secretproviderclasses", Namespace: "shop", Name: "tls-certs", UID: "uid-spc"},
				SourceKind: "SecretProviderClass", Provider: "aws", SecretNames: []string{"tls-b", "tls-a"},
				RemoteRefs: []ExternalSecretRemoteRefSummary{{RemoteKey: "arn:aws:secretsmanager:us-east-1:000000000000:secret:tls"}},
			},
		},
		GatewayRoutes: []GatewayRouteObject{{
			Meta:      ObjectMeta{APIGroup: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes", Namespace: "shop", Name: "checkout", UID: "uid-route", Labels: optionalLabels()},
			RouteKind: "HTTPRoute", GatewayClassName: "istio",
			Hostnames:             []string{"shop.example.test", "api.example.test", "shop.example.test"},
			LoadBalancerIngresses: []string{"10.0.0.5"},
			ParentRefs: []GatewayParentRefSummary{
				{Group: "gateway.networking.k8s.io", Kind: "Gateway", Namespace: "infra", Name: "public", SectionName: "https"},
				{Group: "", Kind: "Service", Namespace: "shop", Name: "checkout-mesh"},
			},
			BackendRefs:    []GatewayBackendRefSummary{{Kind: "Service", Namespace: "shop", Name: "checkout", Port: &port, Weight: &weight}},
			Paths:          []string{"/checkout", "/api"},
			TLSSecretNames: []string{"public-tls"},
		}},
		GitOpsApplications: []GitOpsApplicationObject{
			{
				Meta:           ObjectMeta{APIGroup: "argoproj.io", Version: "v1alpha1", Resource: "applications", Namespace: "argocd", Name: "checkout", UID: "uid-app", Labels: optionalLabels()},
				ControllerKind: "argocd",
				RepoURL:        "https://bot:" + optionalCanary + "@github.com/org/repo.git?private_token=" + optionalCanary + "#frag",
				Path:           "deploy/checkout", TargetRevision: "main", SyncedRevision: "0123abc",
				SyncStatus: "Synced", HealthStatus: "Healthy",
				DestinationServer: "https://admin:" + optionalCanary + "@kubernetes.default.svc?token=" + optionalCanary, DestinationNamespace: "shop",
				Project: "default",
			},
			{
				Meta:           ObjectMeta{APIGroup: "kustomize.toolkit.fluxcd.io", Version: "v1", Resource: "kustomizations", Namespace: "flux-system", Name: "apps", UID: "uid-ks"},
				ControllerKind: "flux", Path: "./apps", SyncedRevision: "main@sha1:abc", SyncStatus: "ReconciliationSucceeded",
			},
			{
				Meta:           ObjectMeta{APIGroup: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases", Namespace: "flux-system", Name: "redis", UID: "uid-hr"},
				ControllerKind: "flux", Chart: "oci://bot:" + optionalCanary + "@ghcr.io/org/charts/redis?token=" + optionalCanary,
			},
			{
				Meta:           ObjectMeta{APIGroup: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases", Namespace: "flux-system", Name: "cache", UID: "uid-hr-cache"},
				ControllerKind: "flux", Chart: "redis",
			},
			{
				Meta:           ObjectMeta{APIGroup: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases", Namespace: "flux-system", Name: "typo", UID: "uid-hr-typo"},
				ControllerKind: "flux", Chart: optionalCanary + "@ghcr.io/org/charts/redis",
			},
			chartRelease("enc-typo", optionalCanary+"%40ghcr.io/org/charts/redis"),
			chartRelease("enc-scheme-typo", "https:/bot:"+optionalCanary+"%40ghcr.io/org/charts/redis"),
			chartRelease("query", "ghcr.io/org/charts/redis?token="+optionalCanary),
			chartRelease("matrix", "ghcr.io/org/charts/redis;jsessionid="+optionalCanary),
			chartRelease("rel-path", "./charts/redis"),
		},
		PlatformResources: platformResourcesFixture(),
		Probes: []OptionalResourceProbe{
			{ResourceScope: ResourceScopeExternalSecrets, GroupVersion: "external-secrets.io/v1", Outcome: OptionalProbeServed},
			{ResourceScope: ResourceScopeFluxHelmReleases, GroupVersion: "helm.toolkit.fluxcd.io/v2", Outcome: OptionalProbeAbsent},
		},
	}
}

// chartRelease returns a Flux HelmRelease named name whose chart is chart.
func chartRelease(name, chart string) GitOpsApplicationObject {
	return GitOpsApplicationObject{
		Meta:           ObjectMeta{APIGroup: "helm.toolkit.fluxcd.io", Version: "v2", Resource: "helmreleases", Namespace: "flux-system", Name: name, UID: "uid-hr-" + name},
		ControllerKind: "flux", Chart: chart,
	}
}

// payloadNamed returns the wire payload of the kind envelope named name.
func payloadNamed(t *testing.T, envelopes []Envelope, kind, name string) map[string]any {
	t.Helper()
	for _, envelope := range envelopesOfKind(envelopes, kind) {
		raw, err := json.Marshal(envelope.Payload)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		if out["name"] == name {
			return out
		}
	}
	t.Fatalf("no %s fact named %q", kind, name)
	return nil
}

func TestOptionalCRDFactsCarryMappedFields(t *testing.T) {
	t.Parallel()

	envelopes := collectCore(t, coreObjectsClient()).Envelopes
	es := payloadNamed(t, envelopes, KubernetesExternalSecretFactKind, "checkout-db")
	wantField(t, es, "source_kind", "ExternalSecret")
	wantField(t, es, "target_secret_name", "checkout-db")
	wantField(t, es, "store_name", "aws-sm")
	wantField(t, es, "store_kind", "ClusterSecretStore")
	wantField(t, es, "refresh_interval", "1h")
	wantField(t, es, "sync_status", "SecretSynced")
	wantField(t, es, "remote_refs", []map[string]any{
		{"remote_key": "prod/checkout/db", "property": "password", "secret_key": "DB_PASSWORD", "version": "AWSCURRENT"},
		{"remote_key": "prod/checkout/db", "property": "username", "secret_key": "DB_USER"},
	})
	wantField(t, es, "labels", map[string]string{"app": "checkout"})
	wantField(t, es, "correlation_anchors", []any{es["object_id"], "prod/checkout/db"})

	spc := payloadNamed(t, envelopes, KubernetesExternalSecretFactKind, "tls-certs")
	wantField(t, spc, "source_kind", "SecretProviderClass")
	wantField(t, spc, "provider", "aws")
	wantField(t, spc, "target_secret_name", nil)

	route := payloadNamed(t, envelopes, KubernetesGatewayRouteFactKind, "checkout")
	wantField(t, route, "route_kind", "HTTPRoute")
	wantField(t, route, "gateway_class_name", "istio")
	wantField(t, route, "hostnames", []string{"api.example.test", "shop.example.test"})
	wantField(t, route, "paths", []string{"/api", "/checkout"})
	wantField(t, route, "tls_secret_names", []string{"public-tls"})
	// A GAMMA Service parent keeps its explicit core group "" on the wire;
	// dropping it to absent would let a reader re-apply the Gateway API
	// default group.
	wantField(t, route, "parent_refs", []map[string]any{
		{"group": "", "kind": "Service", "namespace": "shop", "name": "checkout-mesh"},
		{"group": "gateway.networking.k8s.io", "kind": "Gateway", "namespace": "infra", "name": "public", "section_name": "https"},
	})
	wantField(t, route, "backend_refs", []map[string]any{{"kind": "Service", "namespace": "shop", "name": "checkout", "port": 8080, "weight": 80}})
	wantField(t, route, "labels", map[string]string{"app": "checkout"})

	app := payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "checkout")
	wantField(t, app, "repo_url", "https://github.com/org/repo.git")
	// A legacy single-source app reports its redacted scalar repo URL as the
	// only source_repo_urls entry and carries no sources list. Its
	// destination is the canonical in-cluster server, so the destination
	// cluster is this collector's own cluster.
	wantField(t, app, "source_repo_urls", []string{"https://github.com/org/repo.git"})
	wantField(t, app, "sources", nil)
	wantField(t, app, "destination_server", "https://kubernetes.default.svc")
	wantField(t, app, "destination_name", nil)
	wantField(t, app, "destination_cluster_id", "cluster-freshness-1")
	wantField(t, app, "synced_revision", "0123abc")
	wantField(t, app, "health_status", "Healthy")
	wantField(t, app, "project", "default")
	flux := payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "apps")
	wantField(t, flux, "controller_kind", "flux")
	wantField(t, flux, "repo_url", nil)
	// A Flux HelmRelease chart may be a credentialed URL; it passes
	// redact.RepoURL like every other URL field, while a bare chart name is
	// kept verbatim.
	wantField(t, payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "redis"), "chart", "oci://ghcr.io/org/charts/redis")
	wantField(t, payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "cache"), "chart", "redis")
	wantField(t, payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "typo"), "chart", nil)
	// Every chart passes redact.RepoURL, so an encoded "@" or a bare
	// registry path carrying a query or matrix token never leaks.
	wantField(t, payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "enc-typo"), "chart", nil)
	wantField(t, payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "enc-scheme-typo"), "chart", nil)
	wantField(t, payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "query"), "chart", "ghcr.io/org/charts/redis")
	wantField(t, payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "matrix"), "chart", "ghcr.io/org/charts/redis")
	wantField(t, payloadNamed(t, envelopes, KubernetesGitOpsApplicationFactKind, "rel-path"), "chart", "./charts/redis")
}

// TestExternalSecretTargetsBecomeInferredSecretMetadata proves every Secret
// an ExternalSecret or SecretProviderClass writes gets one inferred
// secret_metadata fact referencing the binding's object ID.
func TestExternalSecretTargetsBecomeInferredSecretMetadata(t *testing.T) {
	t.Parallel()

	envelopes := collectCore(t, coreObjectsClient()).Envelopes
	es := payloadNamed(t, envelopes, KubernetesExternalSecretFactKind, "checkout-db")
	spc := payloadNamed(t, envelopes, KubernetesExternalSecretFactKind, "tls-certs")
	for name, referrer := range map[string]any{"checkout-db": es["object_id"], "tls-a": spc["object_id"], "tls-b": spc["object_id"]} {
		secret := payloadNamed(t, envelopes, KubernetesSecretMetadataFactKind, name)
		wantField(t, secret, "observation_source", "inferred_ref")
		wantField(t, secret, "object_id", SecretObjectID("cluster-freshness-1", "shop", name))
		wantField(t, secret, "referenced_by_object_ids", []any{referrer})
	}
}

func TestOptionalCRDGapsDegradeToScopedPartialWarnings(t *testing.T) {
	t.Parallel()

	client := coreObjectsClient()
	client.optional.Gaps = []OptionalResourceGap{
		{ResourceScope: ResourceScopeArgoApplications, Reason: WarningForbiddenResource},
		{ResourceScope: ResourceScopeGateways, Reason: WarningDiscoveryFailed},
	}
	snapshot := collectCore(t, client)
	if !snapshot.Partial {
		t.Fatal("Partial = false, want a partial generation")
	}
	got := map[string]string{}
	for _, envelope := range envelopesOfKind(snapshot.Envelopes, KubernetesWarningFactKind) {
		scope, _ := envelope.Payload["resource_scope"].(string)
		got[scope], _ = envelope.Payload["reason"].(string)
	}
	if len(got) != 2 || got[ResourceScopeArgoApplications] != WarningForbiddenResource || got[ResourceScopeGateways] != WarningDiscoveryFailed {
		t.Fatalf("warnings by scope = %v", got)
	}
	if n := len(envelopesOfKind(snapshot.Envelopes, KubernetesExternalSecretFactKind)); n != 2 {
		t.Fatalf("external_secret facts = %d, want the rest of the snapshot to commit", n)
	}
	// The kubernetes_live facts, warnings included, pass the pack schemas and
	// the redaction walk. The posture coverage warnings are proven on the
	// wire in clientgo's TestDegradedOptionalFamiliesStillValidateOnTheWire.
	result, err := ToSDKResult(proofClaim(snapshot.Scope, snapshot.Generation, 3), snapshot)
	if err != nil {
		t.Fatalf("ToSDKResult() error = %v", err)
	}
	manifest, coreFacts, schemas, reserved := proofK8sManifest()
	report := conformance.Run(conformance.Request{
		Manifest: manifest, Fixtures: proofK8sOnly([]sdkcollector.Result{result}), Mode: conformance.ModeFixture,
		ReservedFactKinds: reserved, CoreFacts: coreFacts, PayloadSchemas: schemas,
	})
	if !report.OK() {
		t.Fatalf("conformance findings = %#v, want passed", report.Findings)
	}
}

// TestAbsentOptionalCRDsAreSilent proves a cluster serving no optional CRD
// yields no optional facts, no warning, and a complete generation.
func TestAbsentOptionalCRDsAreSilent(t *testing.T) {
	t.Parallel()

	client := coreObjectsClient()
	client.optional = OptionalResources{Probes: []OptionalResourceProbe{{ResourceScope: ResourceScopeExternalSecrets, Outcome: OptionalProbeAbsent}}}
	snapshot := collectCore(t, client)
	if snapshot.Partial {
		t.Fatal("Partial = true, want absent CRDs to leave the generation complete")
	}
	if n := len(envelopesOfKind(snapshot.Envelopes, KubernetesWarningFactKind)); n != 0 {
		t.Fatalf("warnings = %d, want 0", n)
	}
	for _, kind := range KubernetesOptionalCRDFactKinds() {
		if n := len(envelopesOfKind(snapshot.Envelopes, kind)); n != 0 {
			t.Fatalf("%s facts = %d, want 0", kind, n)
		}
	}
}

func TestOptionalResourcesErrorFailsTheSnapshot(t *testing.T) {
	t.Parallel()

	client := coreObjectsClient()
	client.optionalErr = errors.New("discovery unavailable")
	source := portedNewSource(client)
	if _, _, err := source.Next(context.Background()); err == nil || !strings.Contains(err.Error(), "list optional resources") {
		t.Fatalf("Next() error = %v, want the optional resources error", err)
	}
}

// TestOptionalCRDRedactionCanaryPassesConformance proves credentials in repo
// and destination URLs, sensitive-shaped labels, and value-bound SDK safe
// keys never reach the result, which still passes the SDK conformance and
// redaction walk.
func TestOptionalCRDRedactionCanaryPassesConformance(t *testing.T) {
	t.Parallel()

	snapshot := collectCore(t, coreObjectsClient())
	result, err := ToSDKResult(proofClaim(snapshot.Scope, snapshot.Generation, 3), snapshot)
	if err != nil {
		t.Fatalf("ToSDKResult() error = %v", err)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{optionalCanary, "private_token", "secrets-store.csi.k8s.io/used", `"http_tokens"`, `"env_from_secret":"yes"`} {
		if bytes.Contains(raw, []byte(leak)) {
			t.Errorf("result carries %q", leak)
		}
	}
	manifest, coreFacts, schemas, reserved := proofK8sManifest()
	report := conformance.Run(conformance.Request{
		Manifest: manifest, Fixtures: proofK8sOnly([]sdkcollector.Result{result}), Mode: conformance.ModeFixture,
		ReservedFactKinds: reserved, CoreFacts: coreFacts, PayloadSchemas: schemas,
	})
	if !report.OK() {
		t.Fatalf("conformance findings = %#v, want passed", report.Findings)
	}
}

// TestOptionalProbesAreLogged pins the operator signal: one structured line
// per optional family with its discovery outcome.
func TestOptionalProbesAreLogged(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer
	source := portedNewSource(coreObjectsClient())
	source.Logger = slog.New(slog.NewJSONHandler(&buf, nil))
	if _, _, err := source.Next(context.Background()); err != nil {
		t.Fatalf("Next() error = %v", err)
	}
	outcomes := map[string]string{}
	for _, line := range bytes.Split(bytes.TrimSpace(buf.Bytes()), []byte("\n")) {
		var entry map[string]any
		if err := json.Unmarshal(line, &entry); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if entry["msg"] == "kubernetes live optional resource probe" {
			scope, _ := entry["resource_scope"].(string)
			outcomes[scope], _ = entry["outcome"].(string)
		}
	}
	if outcomes[ResourceScopeExternalSecrets] != OptionalProbeServed || outcomes[ResourceScopeFluxHelmReleases] != OptionalProbeAbsent {
		t.Fatalf("probe outcomes = %v", outcomes)
	}
}

func TestFreshnessHintCoversOptionalCRDKinds(t *testing.T) {
	t.Parallel()

	base := collectCore(t, coreObjectsClient()).Generation.FreshnessHint
	for name, mutate := range map[string]func(*fakeClient){
		"remote ref":      func(c *fakeClient) { c.optional.ExternalSecrets[0].RemoteRefs[0].Version = "AWSPREVIOUS" },
		"store provider":  func(c *fakeClient) { c.optional.ExternalSecrets[0].Provider = "vault" },
		"route hostname":  func(c *fakeClient) { c.optional.GatewayRoutes[0].Hostnames = []string{"other.example.test"} },
		"synced revision": func(c *fakeClient) { c.optional.GitOpsApplications[0].SyncedRevision = "fedcba9" },
		"gitops source": func(c *fakeClient) {
			c.optional.GitOpsApplications[0].Sources = []GitOpsSourceObject{{RepoURL: "https://github.com/org/values.git", Ref: "values"}}
		},
		"destination name": func(c *fakeClient) { c.optional.GitOpsApplications[0].DestinationName = "in-cluster" },
	} {
		client := coreObjectsClient()
		mutate(client)
		if hint := collectCore(t, client).Generation.FreshnessHint; hint == base {
			t.Errorf("%s change left the digest unchanged", name)
		}
	}
}
