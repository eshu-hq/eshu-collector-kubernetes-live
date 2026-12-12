// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	corecollector "github.com/eshu-hq/eshu-collector-kubernetes-live/collector"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// TestDegradedPlatformFamiliesStillValidateOnTheWire proves partial RBAC on
// the platform families yields a partial result, not a rejected snapshot:
// each degraded scenario becomes scoped kubernetes_live.warning and
// secrets_iam_coverage_warning facts whose new resource scopes pass the
// contract validator and the pinned payload schemas, while every other
// platform family still commits.
func TestDegradedPlatformFamiliesStillValidateOnTheWire(t *testing.T) {
	t.Parallel()

	forbidden := func(resource string) k8stesting.ReactionFunc {
		return func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: resource}, "", errors.New("denied"))
		}
	}
	notFound := func(resource string) k8stesting.ReactionFunc {
		return func(k8stesting.Action) (bool, runtime.Object, error) {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: resource}, "")
		}
	}
	tests := []struct {
		name      string
		reactors  map[string]k8stesting.ReactionFunc
		wantScope []string
		// wantPlatform is the 11 fixture facts minus what the scenario loses.
		wantPlatform int
	}{
		{
			name:         "forbidden NodePool and dashboard lists",
			reactors:     map[string]k8stesting.ReactionFunc{"nodepools": forbidden("nodepools"), "grafanadashboards": forbidden("grafanadashboards")},
			wantScope:    []string{corecollector.ResourceScopeNodePools, corecollector.ResourceScopeGrafanaDashboards},
			wantPlatform: 9,
		},
		{
			name:         "forbidden XRD list loses its Claim and composite resource",
			reactors:     map[string]k8stesting.ReactionFunc{"compositeresourcedefinitions": forbidden("compositeresourcedefinitions")},
			wantScope:    []string{corecollector.ResourceScopeCrossplaneXRDs},
			wantPlatform: 9,
		},
		{
			name:         "Claim CRD vanished between discovery and list",
			reactors:     map[string]k8stesting.ReactionFunc{"databases": notFound("databases")},
			wantScope:    []string{corecollector.ResourceScopeCrossplaneClaims},
			wantPlatform: 10,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			client := fake.NewClientset(canaryCluster()...)
			adapter, dynamicClient := canaryAdapter(t, client)
			for resource, reactor := range tc.reactors {
				dynamicClient.PrependReactor("list", resource, reactor)
			}
			handler := kubelive.Handler{
				ClientFactory: corecollector.ClientFactoryFunc(func(context.Context, corecollector.ClusterTarget) (corecollector.Client, error) {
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
				t.Fatalf("ValidateResult() error = %v; platform scopes must not fail the snapshot", err)
			}
			schemas := map[string]json.RawMessage{}
			warnings, coverage := map[string]bool{}, map[string]bool{}
			platform := 0
			for _, fact := range result.Facts {
				payloadSchema, ok := fixturepack.SchemaFor(fact.Kind)
				if !ok {
					t.Fatalf("pinned fixture pack ships no schema for %q", fact.Kind)
				}
				schemas[fact.Kind] = payloadSchema
				switch fact.Kind {
				case kubelive.FactKindWarning:
					warnings[fact.Payload["resource_scope"].(string)] = true
				case kubelive.FactKindSecretsIAMCoverageWarning:
					raw, _ := json.Marshal(fact.Payload)
					var payload struct {
						ResourceScope string `json:"resource_scope"`
					}
					_ = json.Unmarshal(raw, &payload)
					coverage[payload.ResourceScope] = true
				case kubelive.FactKindPlatformResource:
					platform++
				}
			}
			if err := conformance.ValidatePayloadSchemas(schemas, result); err != nil {
				t.Fatalf("payload schemas: %v", err)
			}
			for _, scope := range tc.wantScope {
				if !warnings[scope] || !coverage[scope] {
					t.Errorf("scope %q: kubernetes_live.warning = %v, coverage warning = %v (warnings %v, coverage %v)",
						scope, warnings[scope], coverage[scope], warnings, coverage)
				}
			}
			if platform != tc.wantPlatform {
				t.Errorf("platform_resource facts = %d, want %d", platform, tc.wantPlatform)
			}
		})
	}
}
