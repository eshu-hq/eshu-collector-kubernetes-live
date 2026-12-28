// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	fakediscovery "k8s.io/client-go/discovery/fake"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	kubelive "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
)

// Bounded Crossplane managed-resource GET fixtures: Composites referencing
// Upbound AWS IAM Roles from both the v1 (spec.resourceRefs) and v2
// (spec.crossplane.resourceRefs) paths, with the canary in every
// spec.forProvider and non-ARN status.atProvider value.

const managedGroupVersion = "iam.aws.upbound.io/v1beta1"

var managedRoleGVR = schema.GroupVersionResource{Group: "iam.aws.upbound.io", Version: "v1beta1", Resource: "roles"}

func init() {
	optionalGVRs[managedRoleGVR] = "RoleList"
}

// serveManagedRoles makes discovery serve iam.aws.upbound.io/v1beta1 roles
// with Kind Role, cluster-scoped, so Kind-to-resource resolution has the
// real discovery shape to work from.
func serveManagedRoles(t *testing.T, client *fake.Clientset) {
	t.Helper()
	discovery, ok := client.Discovery().(*fakediscovery.FakeDiscovery)
	if !ok {
		t.Fatalf("discovery is %T, want *fake.FakeDiscovery", client.Discovery())
	}
	discovery.Resources = append(discovery.Resources, &metav1.APIResourceList{
		GroupVersion: managedGroupVersion,
		APIResources: []metav1.APIResource{
			{Name: "roles", Kind: "Role", Namespaced: false, Verbs: []string{"get", "list"}},
			{Name: "roles/status", Kind: "Role", Namespaced: false},
		},
	}, &metav1.APIResourceList{
		GroupVersion: "s3.aws.upbound.io/v1beta1",
		APIResources: []metav1.APIResource{
			{Name: "buckets", Kind: "Bucket", Namespaced: false, Verbs: []string{"get", "list"}},
		},
	})
}

// roleRef builds one spec.resourceRefs entry naming an IAM Role.
func roleRef(name string) map[string]any {
	return map[string]any{"apiVersion": managedGroupVersion, "kind": "Role", "name": name}
}

// managedRole builds one Upbound IAM Role managed resource. Only
// status.atProvider.arn may ever be read from it.
func managedRole(name, arn string) runtime.Object {
	return crd(managedGroupVersion, "Role", "", name, map[string]any{
		"spec": map[string]any{
			"forProvider": map[string]any{
				"assumeRolePolicyDocument": canary,
				"inlinePolicy":             []any{map[string]any{"name": "p", "policy": canary}},
			},
			"providerConfigRef": map[string]any{"name": "default"},
		},
		"status": map[string]any{
			"atProvider": map[string]any{"arn": arn, "id": canary, "uniqueId": canary},
			"conditions": []any{platformCondition("Ready", "True", "Available")},
		},
	})
}

// managedAdapter builds an adapter over a fixture cluster holding the XRD,
// the given Composites, and the given managed resources.
func managedAdapter(t *testing.T, objects []runtime.Object, opts ...AdapterOption) (*Adapter, *dynamicfake.FakeDynamicClient) {
	t.Helper()
	client := fake.NewClientset()
	serveGroupVersions(t, client, allOptionalGroupVersions())
	serveManagedRoles(t, client)
	seed := []runtime.Object{xrd("xdatabases.platform.acme.io", platformGroup, "XDatabase", "xdatabases", "Database", "databases")}
	seed = append(seed, objects...)
	dynamicClient := newOptionalDynamic(seed...)
	return NewAdapter(client, append([]AdapterOption{WithDynamicClient(dynamicClient)}, opts...)...), dynamicClient
}

// managedComposites returns three Composites: one referencing a Role the
// v1 way, one the v2 way (plus a duplicate of the first ref), and one
// referencing a Role whose atProvider.arn is not an ARN.
func managedComposites() []runtime.Object {
	return []runtime.Object{
		crd(platformGV, "XDatabase", "", "db-v1", map[string]any{
			"spec": map[string]any{"resourceRefs": []any{roleRef("orders-role")}},
		}),
		crd(platformGV, "XDatabase", "", "db-v2", map[string]any{
			"spec": map[string]any{"crossplane": map[string]any{
				"resourceRefs": []any{roleRef("gov-role"), roleRef("orders-role")},
			}},
		}),
		crd(platformGV, "XDatabase", "", "db-bad", map[string]any{
			"spec": map[string]any{"resourceRefs": []any{roleRef("bad-arn-role")}},
		}),
		managedRole("orders-role", "arn:aws:iam::111122223333:role/orders"),
		managedRole("gov-role", "  arn:aws-us-gov:iam::111122223333:role/gov  "),
		managedRole("bad-arn-role", "not-an-arn"),
	}
}

// getCount counts dynamic GET calls against one resource.
func getCount(actions []k8stesting.Action, resource string) int {
	n := 0
	for _, action := range actions {
		if action.GetVerb() == "get" && action.GetResource().Resource == resource {
			n++
		}
	}
	return n
}

func TestManagedResourcesBoundedGetFromBothRefPaths(t *testing.T) {
	t.Parallel()

	adapter, dynamicClient := managedAdapter(t, managedComposites(),
		WithCrossplaneManagedResources("iam.aws.upbound.io/roles"))
	out := listOptional(t, adapter)

	if got := getCount(dynamicClient.Actions(), "roles"); got != 3 {
		t.Fatalf("GET roles calls = %d, want 3 (one per unique ref, deduplicated)", got)
	}
	for resource := range listedResources(dynamicClient.Actions()) {
		if strings.HasPrefix(resource, "iam.aws.upbound.io/") {
			t.Fatalf("listed %s: managed resources must never be LISTed", resource)
		}
	}
	got := platformByName(out)
	role, ok := got["roles/orders-role"]
	if !ok {
		t.Fatalf("roles/orders-role missing from %v", got)
	}
	if role.Family != kuberneteslive.PlatformFamilyCrossplane || role.Kind != "Role" ||
		role.Meta.APIGroup != "iam.aws.upbound.io" || role.Meta.Version != "v1beta1" || role.Meta.Resource != "roles" {
		t.Fatalf("managed role identity = %+v", role)
	}
	if len(role.CorrelationAnchors) != 1 || role.CorrelationAnchors[0] != "arn:aws:iam::111122223333:role/orders" {
		t.Fatalf("anchors = %v, want the atProvider ARN", role.CorrelationAnchors)
	}
	gov := got["roles/gov-role"]
	if len(gov.CorrelationAnchors) != 1 || gov.CorrelationAnchors[0] != "arn:aws-us-gov:iam::111122223333:role/gov" {
		t.Fatalf("gov anchors = %v, want the trimmed aws-us-gov ARN", gov.CorrelationAnchors)
	}
	if bad := got["roles/bad-arn-role"]; len(bad.CorrelationAnchors) != 0 {
		t.Fatalf("bad-arn anchors = %v, want none: a non-ARN atProvider.arn is ignored", bad.CorrelationAnchors)
	}
	if blob := fmt.Sprintf("%+v", out.PlatformResources); strings.Contains(blob, canary) {
		t.Fatal("canary from spec.forProvider or status.atProvider leaked into a platform resource")
	}
	stats := out.ManagedResources
	if stats == nil {
		t.Fatal("managed resource stats missing")
	}
	if stats.RefsSeen != 4 || stats.Fetched != 3 || stats.ARNAnchored != 2 {
		t.Fatalf("stats = %+v, want seen 4, fetched 3, anchored 2", stats)
	}
	if len(out.Gaps) != 0 {
		t.Fatalf("gaps = %+v, want none", out.Gaps)
	}
}

func TestManagedResourcesDefaultAllowlistMakesNoCalls(t *testing.T) {
	t.Parallel()

	adapter, dynamicClient := managedAdapter(t, managedComposites())
	out := listOptional(t, adapter)
	if got := getCount(dynamicClient.Actions(), "roles"); got != 0 {
		t.Fatalf("GET roles calls = %d, want 0 with the default empty allowlist", got)
	}
	if _, ok := platformByName(out)["roles/orders-role"]; ok {
		t.Fatal("managed role collected without an allowlist entry")
	}
	if out.ManagedResources != nil {
		t.Fatalf("stats = %+v, want nil when the feature is off", out.ManagedResources)
	}
}

func TestManagedResourcesForbiddenAndMissingAreGapsNotFailures(t *testing.T) {
	t.Parallel()

	objects := []runtime.Object{
		crd(platformGV, "XDatabase", "", "db-v1", map[string]any{
			"spec": map[string]any{"resourceRefs": []any{roleRef("orders-role"), roleRef("gone-role")}},
		}),
		managedRole("orders-role", "arn:aws:iam::111122223333:role/orders"),
	}
	adapter, _ := managedAdapter(t, objects,
		WithCrossplaneManagedResources("iam.aws.upbound.io/roles"))
	out, err := adapter.ListOptionalResources(context.Background())
	if err != nil {
		t.Fatalf("ListOptionalResources() error = %v, want a gap for the missing role", err)
	}
	if gapsByScope(out.Gaps)[kuberneteslive.ResourceScopeCrossplaneManagedResources] != kuberneteslive.WarningPartialList {
		t.Fatalf("gaps = %+v, want partial_list for the missing managed resource", out.Gaps)
	}
	if got := out.ManagedResources.Skipped[kuberneteslive.ManagedResourceSkipNotFound]; got != 1 {
		t.Fatalf("skipped[not_found] = %d, want 1 (stats %+v)", got, out.ManagedResources)
	}
	if _, ok := platformByName(out)["roles/orders-role"]; !ok {
		t.Fatal("the surviving role must still collect")
	}

	adapter, dynamicClient := managedAdapter(t, objects,
		WithCrossplaneManagedResources("iam.aws.upbound.io/roles"))
	dynamicClient.PrependReactor("get", "roles", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Group: "iam.aws.upbound.io", Resource: "roles"}, "", errors.New("denied"))
	})
	out, err = adapter.ListOptionalResources(context.Background())
	if err != nil {
		t.Fatalf("ListOptionalResources() error = %v, want a gap when GET is forbidden", err)
	}
	if gapsByScope(out.Gaps)[kuberneteslive.ResourceScopeCrossplaneManagedResources] != kuberneteslive.WarningForbiddenResource {
		t.Fatalf("gaps = %+v, want forbidden_resource when GET is forbidden", out.Gaps)
	}
	if got := out.ManagedResources.Skipped[kuberneteslive.ManagedResourceSkipForbidden]; got != 2 {
		t.Fatalf("skipped[forbidden] = %d, want 2 (stats %+v)", got, out.ManagedResources)
	}
	if out.ManagedResources.Fetched != 0 {
		t.Fatalf("fetched = %d, want 0", out.ManagedResources.Fetched)
	}
}

func TestManagedResourcesCapsStopCleanlyWithWarning(t *testing.T) {
	t.Parallel()

	// One Composite with 40 refs: 32 are attempted, the rest are capped.
	refs := make([]any, 0, 40)
	for i := range 40 {
		refs = append(refs, roleRef(fmt.Sprintf("role-%02d", i)))
	}
	adapter, dynamicClient := managedAdapter(t, []runtime.Object{
		crd(platformGV, "XDatabase", "", "db-wide", map[string]any{
			"spec": map[string]any{"resourceRefs": refs},
		}),
	}, WithCrossplaneManagedResources("iam.aws.upbound.io/roles"))
	out := listOptional(t, adapter)
	if got := getCount(dynamicClient.Actions(), "roles"); got != 32 {
		t.Fatalf("GET roles calls = %d, want the per-composite cap of 32", got)
	}
	if got := out.ManagedResources.Skipped[kuberneteslive.ManagedResourceSkipCapExceeded]; got != 8 {
		t.Fatalf("skipped[cap_exceeded] = %d, want 8 (stats %+v)", got, out.ManagedResources)
	}
	if gapsByScope(out.Gaps)[kuberneteslive.ResourceScopeCrossplaneManagedResources] != kuberneteslive.WarningPartialList {
		t.Fatalf("gaps = %+v, want partial_list when a cap is hit", out.Gaps)
	}

	// Ten Composites with 30 refs each: the per-scan cap stops at 256.
	var composites []runtime.Object
	for c := range 10 {
		refs := make([]any, 0, 30)
		for i := range 30 {
			refs = append(refs, roleRef(fmt.Sprintf("role-%d-%02d", c, i)))
		}
		composites = append(composites, crd(platformGV, "XDatabase", "", fmt.Sprintf("db-%d", c), map[string]any{
			"spec": map[string]any{"resourceRefs": refs},
		}))
	}
	adapter, dynamicClient = managedAdapter(t, composites,
		WithCrossplaneManagedResources("iam.aws.upbound.io/roles"))
	out = listOptional(t, adapter)
	if got := getCount(dynamicClient.Actions(), "roles"); got != 256 {
		t.Fatalf("GET roles calls = %d, want the per-scan cap of 256", got)
	}
	if got := out.ManagedResources.Skipped[kuberneteslive.ManagedResourceSkipCapExceeded]; got != 44 {
		t.Fatalf("skipped[cap_exceeded] = %d, want 44 (stats %+v)", got, out.ManagedResources)
	}
}

func TestManagedResourcesSkipNonAllowlistedAndInvalidRefs(t *testing.T) {
	t.Parallel()

	objects := []runtime.Object{
		crd(platformGV, "XDatabase", "", "db-mixed", map[string]any{
			"spec": map[string]any{"resourceRefs": []any{
				roleRef("orders-role"),
				map[string]any{"apiVersion": "s3.aws.upbound.io/v1beta1", "kind": "Bucket", "name": "data"},
				map[string]any{"apiVersion": "v1", "kind": "Secret", "name": "nope"},
				map[string]any{"kind": "Role", "name": "no-version"},
			}},
		}),
		managedRole("orders-role", "arn:aws-cn:iam::111122223333:role/orders"),
	}
	adapter, dynamicClient := managedAdapter(t, objects,
		WithCrossplaneManagedResources("iam.aws.upbound.io/roles"))
	out := listOptional(t, adapter)
	if got := getCount(dynamicClient.Actions(), "roles"); got != 1 {
		t.Fatalf("GET roles calls = %d, want 1 (only the allowlisted ref)", got)
	}
	stats := out.ManagedResources
	if stats.Skipped[kuberneteslive.ManagedResourceSkipNotAllowlisted] != 1 {
		t.Fatalf("skipped = %+v, want one not_allowlisted (the s3 Bucket)", stats.Skipped)
	}
	if stats.Skipped[kuberneteslive.ManagedResourceSkipInvalidRef] != 2 {
		t.Fatalf("skipped = %+v, want two invalid_ref (core Secret, missing apiVersion)", stats.Skipped)
	}
	role := platformByName(out)["roles/orders-role"]
	if len(role.CorrelationAnchors) != 1 || role.CorrelationAnchors[0] != "arn:aws-cn:iam::111122223333:role/orders" {
		t.Fatalf("anchors = %v, want the aws-cn ARN", role.CorrelationAnchors)
	}
	for _, action := range dynamicClient.Actions() {
		if action.GetResource().Resource == "secrets" {
			t.Fatal("a Secrets call was issued from a managed-resource ref")
		}
	}
}

// TestManagedResourcesValidateOnTheWire proves an ARN-anchored managed
// resource fact and the crossplane_managed_resources warning scope pass
// the result validator and the pinned payload schemas end to end, and
// that no provider payload canary reaches the wire.
func TestManagedResourcesValidateOnTheWire(t *testing.T) {
	t.Parallel()

	objects := []runtime.Object{
		crd(platformGV, "XDatabase", "", "db-v1", map[string]any{
			"spec": map[string]any{"resourceRefs": []any{roleRef("orders-role"), roleRef("gone-role")}},
		}),
		managedRole("orders-role", "arn:aws:iam::111122223333:role/orders"),
	}
	adapter, _ := managedAdapter(t, objects,
		WithCrossplaneManagedResources("iam.aws.upbound.io/roles"))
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
		t.Fatalf("State = %q, statuses %+v; want partial for the missing role", result.State, result.Statuses)
	}
	if _, err := sdk.NewValidator(kubelive.Contract()).ValidateResult(result); err != nil {
		t.Fatalf("ValidateResult() error = %v; the managed-resource scope must not fail the snapshot", err)
	}
	schemas := map[string]json.RawMessage{}
	raw, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), canary) {
		t.Fatal("canary from a managed resource leaked onto the wire")
	}
	anchored, warned := false, false
	for _, fact := range result.Facts {
		payloadSchema, ok := fixturepack.SchemaFor(fact.Kind)
		if !ok {
			t.Fatalf("pinned fixture pack ships no schema for %q", fact.Kind)
		}
		schemas[fact.Kind] = payloadSchema
		switch fact.Kind {
		case kubelive.FactKindPlatformResource:
			if fact.Payload["kind"] == "Role" &&
				fact.Payload["group_version_resource"] == "iam.aws.upbound.io/v1beta1/roles" &&
				strings.Contains(fmt.Sprintf("%v", fact.Payload["correlation_anchors"]), "arn:aws:iam::111122223333:role/orders") {
				anchored = true
			}
		case kubelive.FactKindWarning:
			if fact.Payload["resource_scope"] == kuberneteslive.ResourceScopeCrossplaneManagedResources {
				warned = true
			}
		}
	}
	if err := conformance.ValidatePayloadSchemas(schemas, result); err != nil {
		t.Fatalf("payload schemas: %v", err)
	}
	if !anchored {
		t.Error("no ARN-anchored Role platform_resource fact on the wire")
	}
	if !warned {
		t.Error("no crossplane_managed_resources warning fact on the wire")
	}
}
