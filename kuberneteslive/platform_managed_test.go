// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"strings"
	"testing"
)

// TestResolvePlatformKindUpboundAWSRoles pins the group-qualified roles
// exception: a dynamic Crossplane managed resource named "roles" is
// accepted only under an Upbound AWS provider-family group with a
// non-empty service prefix. Every other denied resource, roles included,
// stays denied under every other group.
func TestResolvePlatformKindUpboundAWSRoles(t *testing.T) {
	t.Parallel()

	for _, group := range []string{"iam.aws.upbound.io", "iam.aws.m.upbound.io", "ec2.aws.upbound.io"} {
		kind, err := ResolvePlatformKind(PlatformFamilyCrossplane, group, "roles", "Role")
		if err != nil || kind != "Role" {
			t.Errorf("ResolvePlatformKind(crossplane, %s/roles) = %q, %v; want Role", group, kind, err)
		}
	}
	for _, tc := range []struct{ group, resource string }{
		{"rbac.authorization.k8s.io", "roles"},
		{"custom.example.com", "roles"},
		{"aws.upbound.io", "roles"},
		{"aws.m.upbound.io", "roles"},
		{".aws.upbound.io", "roles"},
		{"iam.aws.upbound.io", "secrets"},
		{"iam.aws.m.upbound.io", "secrets"},
		{"iam.aws.upbound.io", "configmaps"},
		{"iam.aws.upbound.io", "clusterroles"},
		{"core", "roles"},
		{"", "roles"},
	} {
		if _, err := ResolvePlatformKind(PlatformFamilyCrossplane, tc.group, tc.resource, "Role"); err == nil {
			t.Errorf("ResolvePlatformKind(crossplane, %s/%s) accepted, want denied", tc.group, tc.resource)
		}
	}
	// The exception is dynamic-only: another family may not claim it.
	if _, err := ResolvePlatformKind(PlatformFamilyGrafana, "iam.aws.upbound.io", "roles", "Role"); err == nil {
		t.Error("roles under a non-crossplane family accepted, want denied")
	}
	// An invalid payload kind is still rejected under the exception.
	if _, err := ResolvePlatformKind(PlatformFamilyCrossplane, "iam.aws.upbound.io", "roles", "not a kind"); err == nil {
		t.Error("invalid kind under the roles exception accepted, want denied")
	}
}

// TestPlatformResourceEnvelopeManagedResourceARNAnchor proves a managed
// resource's ARN rides the existing correlation_anchors field and nothing
// else in the payload changes shape.
func TestPlatformResourceEnvelopeManagedResourceARNAnchor(t *testing.T) {
	t.Parallel()

	arn := "arn:aws:iam::111122223333:role/orders"
	envelope, payload, raw := buildPlatform(t, PlatformResourceObject{
		Meta:   platformMeta("iam.aws.upbound.io", "v1beta1", "roles", "", "orders-role"),
		Family: PlatformFamilyCrossplane, Kind: "Role",
		Conditions:         []ConditionSummary{{Type: "Ready", Status: "True", Reason: "Available"}},
		CorrelationAnchors: []string{arn},
	})
	if envelope.FactKind != KubernetesPlatformResourceFactKind {
		t.Fatalf("fact kind = %q", envelope.FactKind)
	}
	if payload.GroupVersionResource != "iam.aws.upbound.io/v1beta1/roles" || payload.Family != "crossplane" || payload.Kind != "Role" {
		t.Fatalf("identity = %+v", payload)
	}
	found := false
	for _, anchor := range payload.CorrelationAnchors {
		found = found || anchor == arn
	}
	if !found {
		t.Fatalf("correlation_anchors = %v, want the ARN %q among them", payload.CorrelationAnchors, arn)
	}
	if strings.Count(raw, arn) != 1 {
		t.Fatalf("ARN appears %d times in payload, want exactly once (correlation_anchors only): %s", strings.Count(raw, arn), raw)
	}
}

// TestValidateCrossplaneManagedResource pins the operator allowlist entry
// contract: <group>/<resource>, normalized lowercase, and accepted by the
// platform rules.
func TestValidateCrossplaneManagedResource(t *testing.T) {
	t.Parallel()

	for entry, want := range map[string]string{
		"iam.aws.upbound.io/roles":   "iam.aws.upbound.io/roles",
		" IAM.AWS.UPBOUND.IO/Roles ": "iam.aws.upbound.io/roles",
		"iam.aws.m.upbound.io/roles": "iam.aws.m.upbound.io/roles",
		"s3.aws.upbound.io/buckets":  "s3.aws.upbound.io/buckets",
	} {
		got, err := ValidateCrossplaneManagedResource(entry)
		if err != nil || got != want {
			t.Errorf("ValidateCrossplaneManagedResource(%q) = %q, %v; want %q", entry, got, err, want)
		}
	}
	for _, entry := range []string{
		"", "roles", "/roles", "iam.aws.upbound.io/", "iam.aws.upbound.io/roles/extra",
		"iam.aws.upbound.io/secrets", "rbac.authorization.k8s.io/roles",
		"custom.example.com/roles", "aws.upbound.io/roles", "apps/deployments",
		"iam.aws.upbound.io/roles with space",
	} {
		if _, err := ValidateCrossplaneManagedResource(entry); err == nil {
			t.Errorf("ValidateCrossplaneManagedResource(%q) accepted, want rejection", entry)
		}
	}
}
