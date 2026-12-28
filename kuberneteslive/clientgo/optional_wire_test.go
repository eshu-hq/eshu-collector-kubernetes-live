// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// TestDegradedOptionalFamiliesStillValidateOnTheWire drives the handler over
// a cluster where Argo CD Applications are forbidden and Gateway API group
// discovery fails. The result is partial, still validates against the
// contract, and every fact (including the posture coverage warnings
// markPartial emits with the optional scopes and the discovery_failed
// reason) passes its pinned pack payload schema.
func TestDegradedOptionalFamiliesStillValidateOnTheWire(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(canaryCluster()...)
	adapter, dynamicClient := canaryAdapter(t, client)
	dynamicClient.PrependReactor("list", "applications", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "argoproj.io", Resource: "applications"}, "", errors.New("denied"))
	})
	gatewayGV := schema.GroupVersion{Group: gatewayAPIGroup, Version: "v1"}
	adapter.discovery = stubDiscovery{inner: client.Discovery(), errs: map[string]error{
		gatewayGV.String(): &discovery.ErrGroupDiscoveryFailed{Groups: map[schema.GroupVersion]error{gatewayGV: errors.New("stale")}},
	}}
	handler := kubelive.Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return adapter, nil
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
	kinds := map[string]int{}
	for _, fact := range result.Facts {
		payloadSchema, ok := fixturepack.SchemaFor(fact.Kind)
		if !ok {
			t.Fatalf("pinned fixture pack ships no schema for %q", fact.Kind)
		}
		schemas[fact.Kind] = payloadSchema
		kinds[fact.Kind]++
	}
	if err := conformance.ValidatePayloadSchemas(schemas, result); err != nil {
		t.Fatalf("payload schemas: %v", err)
	}
	// applications (forbidden) plus gateways, httproutes, grpcroutes
	// (discovery_failed): four of each warning kind.
	if kinds[kubelive.FactKindWarning] != 4 || kinds[kubelive.FactKindSecretsIAMCoverageWarning] != 4 {
		t.Fatalf("warnings = %d / %d, want 4 scoped kubernetes_live.warning and 4 posture coverage warnings",
			kinds[kubelive.FactKindWarning], kinds[kubelive.FactKindSecretsIAMCoverageWarning])
	}
	if kinds[kubelive.FactKindExternalSecret] != 2 || kinds[kubelive.FactKindGitOpsApplication] != 3+len(bypassCharts) || kinds[kubelive.FactKindGatewayRoute] != 0 {
		t.Fatalf("optional facts = %v, want the undegraded families to commit", kinds)
	}
}

// TestMultiSourceGitOpsApplicationOnTheWire drives the handler over a
// multi-source Argo CD Application (Helm chart source, a Git values source
// named by ref, and a second Git source) with credentials in every repo URL,
// plus a legacy single-source Application bound for an external cluster. The
// multi-source fact must carry sources, the sorted deduplicated
// source_repo_urls, destination_name, and the collector's own cluster id as
// destination_cluster_id; the external fact must name its destination but
// never guess a destination cluster id. No credential may reach the wire.
func TestMultiSourceGitOpsApplicationOnTheWire(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset(canaryCluster()...)
	serveGroupVersions(t, client, allOptionalGroupVersions())
	dynamicClient := newOptionalDynamic(
		crd("argoproj.io/v1alpha1", "Application", "argocd", "multi", map[string]any{
			"spec": map[string]any{
				"project": "default",
				"sources": []any{
					map[string]any{"repoURL": "https://bot:" + canaryToken + "@github.com/org/values.git?private_token=" + canaryQuery, "targetRevision": "main", "ref": "values", "helm": map[string]any{"values": "password: " + canary}},
					map[string]any{"repoURL": "https://bot:" + canaryToken + "@charts.example.test?token=" + canaryQuery, "chart": "web", "targetRevision": "1.2.3"},
					map[string]any{"repoURL": "https://github.com/org/app.git", "path": "deploy", "targetRevision": "v2"},
					map[string]any{"repoURL": "https://github.com/org/app.git", "path": "overlay"},
				},
				"destination": map[string]any{"server": "https://kubernetes.default.svc", "namespace": "shop", "name": "in-cluster"},
			},
			"status": map[string]any{"sync": map[string]any{"status": "Synced", "revisions": []any{"aaa", "1.2.3", "bbb", "ccc"}}, "health": map[string]any{"status": "Healthy"}},
		}),
		crd("argoproj.io/v1alpha1", "Application", "argocd", "spoke-app", map[string]any{
			"spec": map[string]any{
				"source":      map[string]any{"repoURL": "https://bot:" + canaryToken + "@github.com/org/spoke.git?token=" + canaryQuery, "path": "deploy", "targetRevision": "main"},
				"destination": map[string]any{"server": "https://eks-spoke.example.com", "namespace": "shop", "name": "spoke"},
			},
			"status": map[string]any{"sync": map[string]any{"status": "Synced", "revision": "ddd"}},
		}),
	)
	adapter := NewAdapter(client, WithDynamicClient(dynamicClient))
	handler := kubelive.Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			return adapter, nil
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
	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{canary, canaryToken, canaryQuery, "private_token"} {
		if strings.Contains(string(wire), leak) {
			t.Fatalf("serialized result leaks %q", leak)
		}
	}
	if _, err := sdk.NewValidator(kubelive.Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
	payloadSchema, ok := fixturepack.SchemaFor(kubelive.FactKindGitOpsApplication)
	if !ok {
		t.Fatalf("pinned fixture pack ships no schema for %q", kubelive.FactKindGitOpsApplication)
	}
	if err := conformance.ValidatePayloadSchemas(map[string]json.RawMessage{kubelive.FactKindGitOpsApplication: payloadSchema}, result); err != nil {
		t.Fatalf("gitops_application payload schema: %v", err)
	}
	gitops := map[string]map[string]any{}
	for _, fact := range result.Facts {
		if fact.Kind != kubelive.FactKindGitOpsApplication {
			continue
		}
		raw, err := json.Marshal(fact.Payload)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatal(err)
		}
		name, _ := payload["name"].(string)
		gitops[name] = payload
	}
	wantWireField := func(payload map[string]any, key string, want any) {
		t.Helper()
		wantRaw, _ := json.Marshal(want)
		gotRaw, _ := json.Marshal(payload[key])
		if string(gotRaw) != string(wantRaw) {
			t.Errorf("%s.%s = %s, want %s", payload["name"], key, gotRaw, wantRaw)
		}
	}
	multi, ok := gitops["multi"]
	if !ok {
		t.Fatalf("no gitops_application fact for multi; got %v", gitops)
	}
	// The scalar fields keep the chart-source selection (argoSource skips
	// the values ref source, which names neither a path nor a chart).
	wantWireField(multi, "repo_url", "https://charts.example.test")
	wantWireField(multi, "chart", "web")
	wantWireField(multi, "synced_revision", "1.2.3")
	wantWireField(multi, "sources", []map[string]any{
		{"repo_url": "https://github.com/org/values.git", "target_revision": "main", "ref": "values"},
		{"repo_url": "https://charts.example.test", "chart": "web", "target_revision": "1.2.3"},
		{"repo_url": "https://github.com/org/app.git", "path": "deploy", "target_revision": "v2"},
		{"repo_url": "https://github.com/org/app.git", "path": "overlay"},
	})
	wantWireField(multi, "source_repo_urls", []string{
		"https://charts.example.test", "https://github.com/org/app.git", "https://github.com/org/values.git",
	})
	wantWireField(multi, "destination_name", "in-cluster")
	wantWireField(multi, "destination_cluster_id", "canary-cluster")
	spoke, ok := gitops["spoke-app"]
	if !ok {
		t.Fatalf("no gitops_application fact for spoke-app; got %v", gitops)
	}
	wantWireField(spoke, "repo_url", "https://github.com/org/spoke.git")
	wantWireField(spoke, "source_repo_urls", []string{"https://github.com/org/spoke.git"})
	wantWireField(spoke, "destination_name", "spoke")
	wantWireField(spoke, "destination_server", "https://eks-spoke.example.com")
	if _, ok := spoke["sources"]; ok {
		t.Errorf("spoke-app sources = %v, want absent for a legacy spec.source app", spoke["sources"])
	}
	if _, ok := spoke["destination_cluster_id"]; ok {
		t.Errorf("spoke-app destination_cluster_id = %v, want absent for an external cluster", spoke["destination_cluster_id"])
	}
}
