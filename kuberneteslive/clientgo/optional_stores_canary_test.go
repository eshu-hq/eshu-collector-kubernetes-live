// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// TestStoreProviderCanaryNeverLeaks drives the real handler over stores whose
// every spec.provider value (region, role ARN, auth secret refs, CA bundle,
// server URL, session tags) and one provider key carry the canary. Both
// store kinds must really be listed, the canary must reach no fact payload,
// serialized result, or log line in either case, and the ExternalSecrets
// must still resolve provider "aws" and "vault" on the wire.
func TestStoreProviderCanaryNeverLeaks(t *testing.T) {
	t.Parallel()

	client := fake.NewClientset()
	serveGroupVersions(t, client, storeGroupVersions())
	dynamicClient := newOptionalDynamic(storeResolutionCRDs()...)
	adapter := NewAdapter(client, WithDynamicClient(dynamicClient))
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
	listed := listedResources(dynamicClient.Actions())
	if listed["external-secrets.io/v1/secretstores"] != 1 || listed["external-secrets.io/v1/clustersecretstores"] != 1 {
		t.Fatalf("store lists = %v, want both store kinds listed once so the canary is really read", listed)
	}
	leaks := []string{canary, canaryLowerKey, "SecretsManager", "000000000000", "caBundle", "tokenSecretRef", "accessKeyIDSecretRef"}
	providers := map[string]string{}
	for _, fact := range result.Facts {
		raw, err := json.Marshal(fact.Payload)
		if err != nil {
			t.Fatalf("marshal %s payload: %v", fact.Kind, err)
		}
		for _, leak := range leaks {
			if strings.Contains(string(raw), leak) {
				t.Errorf("%s payload leaks %q: %s", fact.Kind, leak, raw)
			}
		}
		if fact.Kind != kuberneteslive.KubernetesExternalSecretFactKind {
			continue
		}
		var payload struct {
			Name     string  `json:"name"`
			Provider *string `json:"provider"`
		}
		if err := json.Unmarshal(raw, &payload); err != nil {
			t.Fatalf("decode external_secret payload: %v", err)
		}
		provider := ""
		if payload.Provider != nil {
			provider = *payload.Provider
			if provider == "" {
				t.Errorf("external_secret %s emits provider \"\", want the field absent", payload.Name)
			}
		}
		providers[payload.Name] = provider
	}
	for name, want := range wantStoreProviders {
		if got, ok := providers[name]; !ok || got != want {
			t.Errorf("external_secret %s provider on the wire = %q (present %v), want %q", name, got, ok, want)
		}
	}
	wire, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	for _, leak := range leaks {
		if strings.Contains(string(wire), leak) {
			t.Errorf("serialized result leaks %q", leak)
		}
	}
	for _, leak := range []string{canary, canaryLowerKey} {
		if strings.Contains(logs.String(), leak) {
			t.Errorf("handler log leaks %q", leak)
		}
	}
	if _, err := sdk.NewValidator(kubelive.Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
}

// TestSecretStoreProviderReadsOnlyTheSingleKey pins the key-name rule: one
// lowercased provider-shaped key resolves, anything else fails closed.
func TestSecretStoreProviderReadsOnlyTheSingleKey(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		provider any
		want     string
	}{
		"aws":               {canaryAWSProvider(), "aws"},
		"vault":             {canaryVaultProvider(), "vault"},
		"gcpsm":             {map[string]any{"gcpsm": map[string]any{}}, "gcpsm"},
		"mixed case":        {map[string]any{"onepasswordSDK": map[string]any{}}, "onepasswordsdk"},
		"padded":            {map[string]any{" azurekv ": map[string]any{}}, "azurekv"},
		"two keys":          {map[string]any{"aws": map[string]any{}, "vault": map[string]any{}}, ""},
		"no keys":           {map[string]any{}, ""},
		"canary key":        {map[string]any{canary: map[string]any{}}, ""},
		"hyphenated key":    {map[string]any{"my-provider": map[string]any{}}, ""},
		"leading digit":     {map[string]any{"1password": map[string]any{}}, ""},
		"over long":         {map[string]any{strings.Repeat("a", 33): map[string]any{}}, ""},
		"provider a string": {"aws", ""},
		"provider missing":  {nil, ""},
	} {
		spec := map[string]any{}
		if test.provider != nil {
			spec["provider"] = test.provider
		}
		if got := secretStoreProvider(map[string]any{"spec": spec}); got != test.want {
			t.Errorf("%s: secretStoreProvider() = %q, want %q", name, got, test.want)
		}
	}
}

// TestStoreProviderResolutionCounts proves the adapter counts one outcome per
// ExternalSecret it resolved, for the operator log line the builder writes.
func TestStoreProviderResolutionCounts(t *testing.T) {
	t.Parallel()

	adapter, _ := storeAdapter(t, storeGroupVersions(), storeResolutionCRDs()...)
	out := listOptional(t, adapter)
	want := map[string]int{
		kuberneteslive.ProviderResolutionResolved:          8,
		kuberneteslive.ProviderResolutionStoreNotFound:     2,
		kuberneteslive.ProviderResolutionProviderAmbiguous: 3,
		kuberneteslive.ProviderResolutionMixedStores:       1,
		// generator, unknown-kind, and nameless-ref; no-store names no store
		// and is never counted.
		kuberneteslive.ProviderResolutionUnsupportedRef: 3,
	}
	if len(out.ProviderResolutions) != len(want) {
		t.Fatalf("ProviderResolutions = %v, want %v", out.ProviderResolutions, want)
	}
	for outcome, count := range want {
		if out.ProviderResolutions[outcome] != count {
			t.Errorf("ProviderResolutions[%s] = %d, want %d (all %v)", outcome, out.ProviderResolutions[outcome], count, out.ProviderResolutions)
		}
	}
}

// TestForbiddenStoreListValidatesOnTheWire proves the rollout default for an
// identity without list on clustersecretstores: the result is partial, its
// scoped kubernetes_live.warning and posture coverage warning carry the new
// clustersecretstores scope and pass the contract validator and every pinned
// pack payload schema, and every ExternalSecret still commits, with no
// provider on the ClusterSecretStore references.
func TestForbiddenStoreListValidatesOnTheWire(t *testing.T) {
	t.Parallel()

	handler := kubelive.Handler{
		ClientFactory: kuberneteslive.ClientFactoryFunc(func(context.Context, kuberneteslive.ClusterTarget) (kuberneteslive.Client, error) {
			client := fake.NewClientset()
			serveGroupVersions(t, client, storeGroupVersions())
			dynamicClient := newOptionalDynamic(storeResolutionCRDs()...)
			dynamicClient.PrependReactor("list", "clustersecretstores", func(k8stesting.Action) (bool, runtime.Object, error) {
				return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "external-secrets.io", Resource: "clustersecretstores"}, "", errors.New("denied"))
			})
			return NewAdapter(client, WithDynamicClient(dynamicClient)), nil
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
		t.Fatalf("State = %q, want partial", result.State)
	}
	if _, err := sdk.NewValidator(kubelive.Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult() error = %v", err)
	}
	schemas := map[string]json.RawMessage{}
	warnings := map[string]int{}
	providers := map[string]string{}
	for _, fact := range result.Facts {
		payloadSchema, ok := fixturepack.SchemaFor(fact.Kind)
		if !ok {
			t.Fatalf("pinned fixture pack ships no schema for %q", fact.Kind)
		}
		schemas[fact.Kind] = payloadSchema
		switch fact.Kind {
		case kubelive.FactKindWarning, kubelive.FactKindSecretsIAMCoverageWarning:
			if fact.Payload["resource_scope"] == kuberneteslive.ResourceScopeClusterSecretStores {
				warnings[fact.Kind]++
			}
		case kuberneteslive.KubernetesExternalSecretFactKind:
			name, _ := fact.Payload["name"].(string)
			provider := ""
			if raw, ok := fact.Payload["provider"]; ok {
				provider = fmt.Sprint(raw)
			}
			providers[name] = provider
		}
	}
	if err := conformance.ValidatePayloadSchemas(schemas, result); err != nil {
		t.Fatalf("payload schemas: %v", err)
	}
	if warnings[kubelive.FactKindWarning] != 1 || warnings[kubelive.FactKindSecretsIAMCoverageWarning] != 1 {
		t.Fatalf("clustersecretstores warnings = %v, want one kubernetes_live.warning and one posture coverage warning", warnings)
	}
	if len(providers) != len(wantStoreProviders) {
		t.Fatalf("external_secret facts = %d, want all %d despite the forbidden store list", len(providers), len(wantStoreProviders))
	}
	if providers["orders-db"] != "aws" || providers["cluster-db"] != "" || providers["pick-cluster"] != "" {
		t.Fatalf("providers = %v, want orders-db aws and no provider on ClusterSecretStore refs", providers)
	}
}
