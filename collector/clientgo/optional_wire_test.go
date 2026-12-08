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
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	corecollector "github.com/eshu-hq/eshu-collector-kubernetes-live/collector"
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
