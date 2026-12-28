// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

func TestExternalSecretObjectMapsReferencesOnly(t *testing.T) {
	t.Parallel()

	meta := kuberneteslive.ObjectMeta{Namespace: "shop", Name: "checkout-db"}
	obj := canaryCRDs()[0].(interface{ UnstructuredContent() map[string]any }).UnstructuredContent()
	got := externalSecretObject(meta, obj)
	want := kuberneteslive.ExternalSecretObject{
		Meta: meta, SourceKind: "ExternalSecret",
		TargetSecretName: "checkout-db", SecretNames: []string{"checkout-db"},
		StoreName: "aws-sm", StoreKind: "ClusterSecretStore",
		RemoteRefs: []kuberneteslive.ExternalSecretRemoteRefSummary{
			{RemoteKey: "prod/checkout/db", Property: "password", Version: "AWSCURRENT", SecretKey: "DB_PASSWORD"},
			{RemoteKey: "prod/checkout/extra"},
		},
		RefreshInterval: "1h", SyncStatus: "SecretSynced",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("externalSecretObject() =\n%+v\nwant\n%+v", got, want)
	}
	explicit := externalSecretObject(meta, map[string]any{"spec": map[string]any{"target": map[string]any{"name": "renamed"}}})
	if explicit.TargetSecretName != "renamed" || explicit.StoreKind != "" {
		t.Fatalf("explicit target = %+v, want renamed and no store kind without a store", explicit)
	}
}

func TestSecretProviderClassObjectParsesProviderObjectLists(t *testing.T) {
	t.Parallel()

	meta := kuberneteslive.ObjectMeta{Namespace: "shop", Name: "spc"}
	cases := []struct {
		name       string
		parameters map[string]any
		want       []kuberneteslive.ExternalSecretRemoteRefSummary
	}{
		{
			name:       "aws with alias mapped to a secret key",
			parameters: map[string]any{"objects": "- objectName: arn:tls\n  objectAlias: tls\n  objectVersion: v2\n", "region": "us-east-1"},
			want:       []kuberneteslive.ExternalSecretRemoteRefSummary{{RemoteKey: "arn:tls", Version: "v2", SecretKey: "tls.crt"}},
		},
		{
			name:       "vault secret path and key",
			parameters: map[string]any{"objects": "- objectName: db\n  secretPath: secret/data/db\n  secretKey: password\n", "vaultAddress": "https://vault:8200"},
			want:       []kuberneteslive.ExternalSecretRemoteRefSummary{{RemoteKey: "secret/data/db", Property: "password"}},
		},
		{
			name:       "azure nested array",
			parameters: map[string]any{"objects": "array:\n  - |\n    objectName: kv-secret\n    objectType: secret\n    objectVersion: \"\"\n", "tenantId": "tenant"},
			want:       []kuberneteslive.ExternalSecretRemoteRefSummary{{RemoteKey: "kv-secret"}},
		},
		{
			name:       "gcp secrets",
			parameters: map[string]any{"secrets": "- resourceName: projects/p/secrets/s/versions/latest\n  path: s.txt\n"},
			want:       []kuberneteslive.ExternalSecretRemoteRefSummary{{RemoteKey: "projects/p/secrets/s/versions/latest"}},
		},
		{name: "malformed yaml", parameters: map[string]any{"objects": "- objectName: [unclosed"}},
		{name: "non-string objects", parameters: map[string]any{"objects": int64(3)}},
		{name: "object without a name", parameters: map[string]any{"objects": "- objectType: secret\n"}},
	}
	for _, tc := range cases {
		obj := map[string]any{"spec": map[string]any{
			"provider":   "aws",
			"parameters": tc.parameters,
			"secretObjects": []any{map[string]any{
				"secretName": "tls-secret",
				"data":       []any{map[string]any{"objectName": "tls", "key": "tls.crt"}},
			}},
		}}
		got := secretProviderClassObject(meta, obj)
		if !reflect.DeepEqual(got.RemoteRefs, tc.want) {
			t.Errorf("%s: RemoteRefs = %+v, want %+v", tc.name, got.RemoteRefs, tc.want)
		}
		if got.TargetSecretName != "tls-secret" || got.Provider != "aws" {
			t.Errorf("%s: target %q provider %q", tc.name, got.TargetSecretName, got.Provider)
		}
	}
	several := secretProviderClassObject(meta, map[string]any{"spec": map[string]any{"secretObjects": []any{
		map[string]any{"secretName": "b"}, map[string]any{"secretName": "a"}, map[string]any{"secretName": "a"},
	}}})
	if several.TargetSecretName != "" || !reflect.DeepEqual(several.SecretNames, []string{"a", "b"}) {
		t.Fatalf("several secretObjects = target %q names %v, want no single target and [a b]", several.TargetSecretName, several.SecretNames)
	}
}

func TestGatewayRouteObjectResolvesParentsAndDefaults(t *testing.T) {
	t.Parallel()

	gateways := map[string]gatewayInfo{
		"infra/public":  {className: "istio", addresses: []string{"10.0.0.5"}, tlsNames: []string{"public-tls"}},
		"infra/private": {className: "envoy", addresses: []string{"10.0.0.6"}},
	}
	meta := kuberneteslive.ObjectMeta{Namespace: "shop", Name: "checkout"}
	port := int32(8080)
	obj := map[string]any{"spec": map[string]any{
		"hostnames":  []any{"shop.example.test", int64(7)},
		"parentRefs": []any{map[string]any{"name": "public", "namespace": "infra"}, map[string]any{"name": "local"}},
		"rules": []any{map[string]any{
			"matches":     []any{map[string]any{"path": map[string]any{"value": "/a"}}},
			"backendRefs": []any{map[string]any{"name": "checkout", "port": int64(8080)}, "not-an-object"},
		}},
	}}
	got := gatewayRouteObject(meta, "HTTPRoute", obj, gateways)
	want := kuberneteslive.GatewayRouteObject{
		Meta: meta, RouteKind: "HTTPRoute", GatewayClassName: "istio",
		Hostnames:             []string{"shop.example.test"},
		LoadBalancerIngresses: []string{"10.0.0.5"},
		TLSSecretNames:        []string{"public-tls"},
		ParentRefs: []kuberneteslive.GatewayParentRefSummary{
			{Group: gatewayAPIGroup, Kind: "Gateway", Namespace: "infra", Name: "public"},
			{Group: gatewayAPIGroup, Kind: "Gateway", Namespace: "shop", Name: "local"},
		},
		BackendRefs: []kuberneteslive.GatewayBackendRefSummary{{Kind: "Service", Namespace: "shop", Name: "checkout", Port: &port}},
		Paths:       []string{"/a"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("gatewayRouteObject() =\n%+v\nwant\n%+v", got, want)
	}
	split := gatewayRouteObject(meta, "HTTPRoute", map[string]any{"spec": map[string]any{"parentRefs": []any{
		map[string]any{"name": "public", "namespace": "infra"},
		map[string]any{"name": "private", "namespace": "infra"},
		map[string]any{"name": "mesh", "kind": "Service", "group": ""},
	}}}, gateways)
	if split.GatewayClassName != "" || len(split.LoadBalancerIngresses) != 2 {
		t.Fatalf("two parent classes = %+v, want no single class and both addresses", split)
	}
	if got := split.ParentRefs[2]; got.Group != "" || got.Kind != "Service" {
		t.Fatalf("GAMMA Service parent = %+v, want the explicit core group \"\" kept", got)
	}
}

// TestGatewayRouteSectionNameScopesListenerTLS proves a parentRef naming one
// listener (sectionName) inherits only that listener's certificate Secret
// names, while a parentRef with no sectionName inherits every listener's.
func TestGatewayRouteSectionNameScopesListenerTLS(t *testing.T) {
	t.Parallel()

	gateways := map[string]gatewayInfo{}
	gatewayInto(gateways, &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{"namespace": "infra", "name": "public"},
		"spec": map[string]any{"listeners": []any{
			map[string]any{"name": "http", "protocol": "HTTP", "port": int64(80)},
			map[string]any{"name": "https", "protocol": "HTTPS", "port": int64(443), "tls": map[string]any{"certificateRefs": []any{
				map[string]any{"name": "public-tls"},
				map[string]any{"name": "vault-cert", "group": "example.com", "kind": "VaultCert"},
			}}},
			map[string]any{"name": "admin", "protocol": "HTTPS", "port": int64(8443), "tls": map[string]any{"certificateRefs": []any{
				map[string]any{"name": "admin-tls", "kind": "Secret"},
			}}},
		}},
	}})
	meta := kuberneteslive.ObjectMeta{Namespace: "shop", Name: "r"}
	routeTLS := func(parent map[string]any) []string {
		return gatewayRouteObject(meta, "HTTPRoute", map[string]any{"spec": map[string]any{"parentRefs": []any{parent}}}, gateways).TLSSecretNames
	}
	if got := routeTLS(map[string]any{"name": "public", "namespace": "infra", "sectionName": "http"}); len(got) != 0 {
		t.Fatalf("HTTP-listener route TLS = %v, want none", got)
	}
	if got := routeTLS(map[string]any{"name": "public", "namespace": "infra", "sectionName": "https"}); !reflect.DeepEqual(got, []string{"public-tls"}) {
		t.Fatalf("HTTPS-listener route TLS = %v, want [public-tls]", got)
	}
	if got := routeTLS(map[string]any{"name": "public", "namespace": "infra"}); !reflect.DeepEqual(got, []string{"public-tls", "admin-tls"}) {
		t.Fatalf("whole-Gateway route TLS = %v, want [public-tls admin-tls]", got)
	}
	if got := routeTLS(map[string]any{"name": "public", "namespace": "infra", "sectionName": "missing"}); len(got) != 0 {
		t.Fatalf("unknown-listener route TLS = %v, want none", got)
	}
}

func TestGitOpsApplicationMappers(t *testing.T) {
	t.Parallel()

	meta := kuberneteslive.ObjectMeta{Namespace: "argocd", Name: "app"}
	multi := argoApplicationObject(meta, map[string]any{
		"spec": map[string]any{
			"sources": []any{
				map[string]any{"repoURL": "https://github.com/org/values.git", "ref": "values", "helm": map[string]any{"values": "password: never-read"}},
				map[string]any{"repoURL": "https://charts.example.test", "chart": "web", "targetRevision": "1.2.3"},
				map[string]any{"repoURL": "https://github.com/org/app.git", "path": "deploy", "targetRevision": "main"},
			},
			"destination": map[string]any{"server": "https://kubernetes.default.svc", "namespace": "shop", "name": "in-cluster"},
		},
		"status": map[string]any{"sync": map[string]any{"status": "OutOfSync", "revisions": []any{"aaa", "1.2.3", "bbb"}}},
	})
	if multi.RepoURL != "https://charts.example.test" || multi.Chart != "web" || multi.SyncedRevision != "1.2.3" || multi.SyncStatus != "OutOfSync" {
		t.Fatalf("multi-source app = %+v, want the chart source and its revision", multi)
	}
	// Sources carries every spec.sources entry (the values ref source the
	// scalar selection skips included), and destination.name is mapped.
	wantSources := []kuberneteslive.GitOpsSourceObject{
		{RepoURL: "https://github.com/org/values.git", Ref: "values"},
		{RepoURL: "https://charts.example.test", Chart: "web", TargetRevision: "1.2.3"},
		{RepoURL: "https://github.com/org/app.git", Path: "deploy", TargetRevision: "main"},
	}
	if !reflect.DeepEqual(multi.Sources, wantSources) {
		t.Fatalf("multi-source Sources =\n%+v\nwant\n%+v", multi.Sources, wantSources)
	}
	if multi.DestinationName != "in-cluster" || multi.DestinationServer != "https://kubernetes.default.svc" {
		t.Fatalf("multi-source destination = name %q server %q", multi.DestinationName, multi.DestinationServer)
	}
	fallback := argoApplicationObject(meta, map[string]any{"spec": map[string]any{"sources": []any{map[string]any{"repoURL": "https://github.com/org/only.git"}}}})
	if fallback.RepoURL != "https://github.com/org/only.git" {
		t.Fatalf("fallback source = %+v", fallback)
	}
	if !reflect.DeepEqual(fallback.Sources, []kuberneteslive.GitOpsSourceObject{{RepoURL: "https://github.com/org/only.git"}}) {
		t.Fatalf("fallback Sources = %+v, want the single spec.sources entry", fallback.Sources)
	}
	// A legacy spec.source application has no spec.sources: Sources stays nil.
	legacy := argoApplicationObject(meta, map[string]any{"spec": map[string]any{
		"source":      map[string]any{"repoURL": "https://github.com/org/repo.git", "path": "deploy"},
		"destination": map[string]any{"server": "https://eks-spoke.example.com", "name": "spoke", "namespace": "shop"},
	}})
	if legacy.Sources != nil || legacy.RepoURL != "https://github.com/org/repo.git" || legacy.Path != "deploy" {
		t.Fatalf("legacy app = %+v, want scalar source only and nil Sources", legacy)
	}
	if legacy.DestinationName != "spoke" || legacy.DestinationServer != "https://eks-spoke.example.com" {
		t.Fatalf("legacy destination = name %q server %q", legacy.DestinationName, legacy.DestinationServer)
	}
	if got := argoSources(map[string]any{"sources": []any{"not-an-object"}}); got != nil {
		t.Fatalf("argoSources(non-object entries) = %+v, want nil", got)
	}
	if empty := argoApplicationObject(meta, map[string]any{}); empty.RepoURL != "" || empty.ControllerKind != controllerArgoCD {
		t.Fatalf("empty app = %+v", empty)
	}
	appSet := argoApplicationSetObject(meta, map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{
		"project": "fleet", "source": map[string]any{"repoURL": "https://github.com/org/fleet.git", "path": "{{path}}"},
	}}}})
	if appSet.Project != "fleet" || appSet.Path != "{{path}}" || appSet.SyncStatus != "" {
		t.Fatalf("applicationset = %+v", appSet)
	}
	release := fluxHelmReleaseObject(meta, map[string]any{
		"spec":   map[string]any{"chart": map[string]any{"spec": map[string]any{"chart": "redis", "version": "18.x"}}, "targetNamespace": "cache"},
		"status": map[string]any{"lastAttemptedRevision": "18.1.0", "conditions": []any{map[string]any{"type": "Ready", "status": "False"}}},
	})
	if release.Chart != "redis" || release.TargetRevision != "18.x" || release.SyncedRevision != "18.1.0" || release.SyncStatus != "False" || release.DestinationNamespace != "cache" {
		t.Fatalf("helmrelease = %+v", release)
	}
}

func TestNestedInt32BoundsAndTypes(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		value any
		want  *int32
	}{
		"int64":        {int64(5), int32Ptr(5)},
		"int32":        {int32(6), int32Ptr(6)},
		"int":          {7, int32Ptr(7)},
		"whole float":  {float64(8), int32Ptr(8)},
		"fractional":   {8.5, nil},
		"out of range": {int64(1) << 40, nil},
		"string":       {"8080", nil},
	} {
		got := nestedInt32(map[string]any{"port": tc.value}, "port")
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: nestedInt32 = %v, want %v", name, got, tc.want)
		}
	}
	if nestedInt32(map[string]any{}, "port") != nil || nestedMap(map[string]any{"a": "x"}, "a", "b") != nil {
		t.Fatal("missing or mistyped paths must read as absent")
	}
}

// TestArgoSourceEmptySourceDoesNotMaskSources proves an empty spec.source
// object (some tools write `source: {}` beside a multi-source spec.sources)
// does not hide spec.sources.
func TestArgoSourceEmptySourceDoesNotMaskSources(t *testing.T) {
	t.Parallel()

	source, index := argoSource(map[string]any{
		"source":  map[string]any{},
		"sources": []any{map[string]any{"ref": "values"}, map[string]any{"repoURL": "https://github.com/org/app.git", "path": "deploy"}},
	})
	if index != 1 || nestedString(source, "path") != "deploy" {
		t.Fatalf("argoSource() = %v at %d, want the spec.sources[1] path entry", source, index)
	}
}
