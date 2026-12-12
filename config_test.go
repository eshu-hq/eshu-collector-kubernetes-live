// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"strings"
	"testing"

	corecollector "github.com/eshu-hq/eshu-collector-kubernetes-live/collector"
)

func liveScopeID(t *testing.T) string {
	t.Helper()
	scopeID, err := corecollector.ClusterScopeID("ops-qa-1")
	if err != nil {
		t.Fatal(err)
	}
	return scopeID
}

func validLiveTargetConfig() map[string]any {
	return map[string]any{
		"cluster_id": "ops-qa-1",
		"source_uri": "https://kubernetes.default.svc",
	}
}

// TestResolveTargetRejectsUnknownFieldsClosed proves the config surface fails
// closed: an unknown key is rejected without naming it, because a pasted
// credential must never be echoed back.
func TestResolveTargetRejectsUnknownFieldsClosed(t *testing.T) {
	t.Parallel()

	config := validLiveTargetConfig()
	config["token"] = "SECRET"
	_, _, err := resolveTarget(config, liveScopeID(t))
	if err == nil {
		t.Fatal("resolveTarget() error = nil, want unknown-field rejection")
	}
	if strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("rejection echoes the key or value: %v", err)
	}
}

// TestResolveTargetRequiresClusterID proves a blank cluster identity fails
// fast: the scope anchor must be operator-declared and stable.
func TestResolveTargetRequiresClusterID(t *testing.T) {
	t.Parallel()

	config := validLiveTargetConfig()
	delete(config, "cluster_id")
	if _, _, err := resolveTarget(config, liveScopeID(t)); err == nil {
		t.Fatal("resolveTarget() error = nil, want cluster_id rejection")
	}
}

// TestResolveTargetRequiresSourceURI proves a blank source URI fails fast:
// the host validator requires one on every fact.
func TestResolveTargetRequiresSourceURI(t *testing.T) {
	t.Parallel()

	config := validLiveTargetConfig()
	delete(config, "source_uri")
	if _, _, err := resolveTarget(config, liveScopeID(t)); err == nil {
		t.Fatal("resolveTarget() error = nil, want source_uri rejection")
	}
}

// TestResolveTargetEnforcesScopeInSingleTargetMode proves single-target mode
// enforces claim-scope matching at config decode: a claim for another
// cluster is rejected here instead of being scanned.
func TestResolveTargetEnforcesScopeInSingleTargetMode(t *testing.T) {
	t.Parallel()

	config := validLiveTargetConfig()
	if _, _, err := resolveTarget(config, liveScopeID(t)); err != nil {
		t.Fatalf("resolveTarget(matching) error = %v, want the configured target", err)
	}
	_, _, err := resolveTarget(config, "kubernetes_live:does-not-match")
	if err == nil {
		t.Fatal("resolveTarget(mismatched single target) error = nil, want scope rejection")
	}
	if !strings.Contains(err.Error(), "no configured target matches scope_id") {
		t.Fatalf("rejection = %v, want scope mismatch", err)
	}
}

// TestResolveTargetReadsPerTargetLimits proves the documented limits knob is
// wired: a snake_case limits object decodes into the enforcement bounds the
// handler uses, instead of failing closed as an unknown field.
func TestResolveTargetReadsPerTargetLimits(t *testing.T) {
	t.Parallel()

	config := validLiveTargetConfig()
	config["limits"] = map[string]any{
		"max_records_per_claim": 100,
		"max_payload_bytes":     2048,
		"max_result_bytes":      4096,
		"claim_timeout_seconds": 60,
	}
	_, limits, err := resolveTarget(config, liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	want := ResourceUse{
		MaxRecordsPerClaim:  100,
		MaxPayloadBytes:     2048,
		MaxResultBytes:      4096,
		ClaimTimeoutSeconds: 60,
	}
	if limits != want {
		t.Fatalf("limits = %+v, want %+v", limits, want)
	}
}

// TestResolveTargetAcceptsTopLevelLimitsSnakeCase proves the host envelope's
// snake_case spelling of the same four budget keys decodes identically.
func TestResolveTargetAcceptsTopLevelLimitsSnakeCase(t *testing.T) {
	t.Parallel()

	config := map[string]any{
		"targets": []any{validLiveTargetConfig()},
		"limits": map[string]any{
			"max_records_per_claim": 100,
			"max_payload_bytes":     2048,
			"max_result_bytes":      4096,
			"claim_timeout_seconds": 60,
		},
	}
	_, limits, err := resolveTarget(config, liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	if limits.MaxRecordsPerClaim != 100 || limits.MaxPayloadBytes != 2048 ||
		limits.MaxResultBytes != 4096 || limits.ClaimTimeoutSeconds != 60 {
		t.Fatalf("limits = %+v, want the top-level budgets", limits)
	}
}

// TestResolveTargetAcceptsTopLevelLimitsCamelCase proves the host's camelCase
// spelling of the same four budget keys decodes identically: the host sends
// claimTimeoutSeconds/maxPayloadBytes/maxRecordsPerClaim/maxResultBytes.
func TestResolveTargetAcceptsTopLevelLimitsCamelCase(t *testing.T) {
	t.Parallel()

	config := map[string]any{
		"targets": []any{validLiveTargetConfig()},
		"limits": map[string]any{
			"maxRecordsPerClaim":  100,
			"maxPayloadBytes":     2048,
			"maxResultBytes":      4096,
			"claimTimeoutSeconds": 60,
		},
	}
	_, limits, err := resolveTarget(config, liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget(camelCase envelope) error = %v", err)
	}
	if limits.MaxRecordsPerClaim != 100 || limits.MaxPayloadBytes != 2048 ||
		limits.MaxResultBytes != 4096 || limits.ClaimTimeoutSeconds != 60 {
		t.Fatalf("limits = %+v, want the top-level budgets", limits)
	}
}

// TestResolveTargetPrefersPerTargetLimitsOverTopLevel proves precedence: the
// matched target's own bounds win where set and the top-level envelope fills
// only the gaps, before the handler bounds and built-in defaults.
func TestResolveTargetPrefersPerTargetLimitsOverTopLevel(t *testing.T) {
	t.Parallel()

	target := validLiveTargetConfig()
	target["limits"] = map[string]any{"max_records_per_claim": 111}
	config := map[string]any{
		"targets": []any{target},
		"limits": map[string]any{
			"max_records_per_claim": 100,
			"max_payload_bytes":     2048,
			"max_result_bytes":      4096,
			"claim_timeout_seconds": 60,
		},
	}
	_, limits, err := resolveTarget(config, liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	want := ResourceUse{
		MaxRecordsPerClaim:  111,
		MaxPayloadBytes:     2048,
		MaxResultBytes:      4096,
		ClaimTimeoutSeconds: 60,
	}
	if limits != want {
		t.Fatalf("limits = %+v, want %+v (per-target wins, envelope fills gaps)", limits, want)
	}
}

// TestResolveTargetAcceptsPerTargetCamelCaseLimits proves the camelCase
// tolerance also covers a target's own limits object: the host forwards the
// subtree verbatim, so an operator camelCase spelling there must not fail.
func TestResolveTargetAcceptsPerTargetCamelCaseLimits(t *testing.T) {
	t.Parallel()

	config := validLiveTargetConfig()
	config["limits"] = map[string]any{"maxRecordsPerClaim": 100}
	_, limits, err := resolveTarget(config, liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	if limits.MaxRecordsPerClaim != 100 {
		t.Fatalf("limits.MaxRecordsPerClaim = %d, want 100", limits.MaxRecordsPerClaim)
	}
}

// TestResolveTargetRejectsUnknownLimitsField proves the limits object stays
// fail-closed in both spellings: an unknown bound is rejected without naming
// it, because a misplaced credential key must never be echoed.
func TestResolveTargetRejectsUnknownLimitsField(t *testing.T) {
	t.Parallel()

	for name, limits := range map[string]map[string]any{
		"top-level":         {"max_records_per_claim": 100, "token": "SECRET"},
		"per-target":        {"maxRecordsPerClaim": 100, "token": "SECRET"},
		"top-level-unknown": {"mex_records_per_claim": 100},
	} {
		config := map[string]any{"targets": []any{validLiveTargetConfig()}}
		if name == "per-target" {
			target := validLiveTargetConfig()
			target["limits"] = limits
			config["targets"] = []any{target}
		} else {
			config["limits"] = limits
		}
		_, _, err := resolveTarget(config, liveScopeID(t))
		if err == nil {
			t.Fatalf("%s: resolveTarget() error = nil, want unknown-field rejection", name)
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "token") || strings.Contains(err.Error(), "mex_") {
			t.Fatalf("%s: rejection echoes the key or value: %v", name, err)
		}
	}
}

// TestResolveTargetRejectsNonObjectTopLevelLimits proves a top-level limits
// value that is not an object fails bounded without echoing the value.
func TestResolveTargetRejectsNonObjectTopLevelLimits(t *testing.T) {
	t.Parallel()

	config := map[string]any{
		"targets": []any{validLiveTargetConfig()},
		"limits":  "SECRET",
	}
	_, _, err := resolveTarget(config, liveScopeID(t))
	if err == nil {
		t.Fatal("resolveTarget() error = nil, want limits type rejection")
	}
	if strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("rejection echoes the value: %v", err)
	}
}

// eksTargetConfig is a valid cross-account EKS target: a central assume-role
// into the cluster account plus the EKS cluster name.
func eksTargetConfig() map[string]any {
	config := validLiveTargetConfig()
	config["provider"] = "eks"
	config["aws"] = map[string]any{
		"region": "us-east-1",
		"assume_role": map[string]any{
			"mode":        "central_assume_role",
			"role_arn":    "arn:aws:iam::111122223333:role/eshu-aws-collector-cross-account-role",
			"external_id": "eshu-ops-qa-collector",
		},
	}
	config["eks"] = map[string]any{"cluster_name": "ops-qa"}
	return config
}

// TestResolveTargetMapsEKSCentralAssumeRole proves the documented EKS block
// decodes into the emission core's target with the role, external ID, region,
// and cluster name intact.
func TestResolveTargetMapsEKSCentralAssumeRole(t *testing.T) {
	t.Parallel()

	target, _, err := resolveTarget(eksTargetConfig(), liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	if target.EKS == nil || target.EKS.ClusterName != "ops-qa" {
		t.Fatalf("EKS = %+v, want cluster ops-qa", target.EKS)
	}
	if target.AWS == nil || target.AWS.Region != "us-east-1" || target.AWS.AssumeRole == nil {
		t.Fatalf("AWS = %+v, want region and assume role", target.AWS)
	}
	role := target.AWS.AssumeRole
	if role.Mode != "central_assume_role" ||
		role.RoleARN != "arn:aws:iam::111122223333:role/eshu-aws-collector-cross-account-role" ||
		role.ExternalID != "eshu-ops-qa-collector" {
		t.Fatalf("AssumeRole = %+v, want the configured central role", role)
	}
}

// TestResolveTargetAcceptsEKSWithAmbientCredentials proves an EKS target may
// omit assume_role: the cluster then lives in the collector's own account and
// ambient (IRSA) credentials apply.
func TestResolveTargetAcceptsEKSWithAmbientCredentials(t *testing.T) {
	t.Parallel()

	config := eksTargetConfig()
	config["aws"] = map[string]any{"region": "us-east-1"}
	target, _, err := resolveTarget(config, liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	if target.AWS == nil || target.AWS.AssumeRole != nil {
		t.Fatalf("AWS = %+v, want ambient credentials without an assume role", target.AWS)
	}
}

// TestResolveTargetKeepsNonEKSTargetsUnchanged proves a target with neither
// aws nor eks keeps the in_cluster and kubeconfig behavior byte for byte.
func TestResolveTargetKeepsNonEKSTargetsUnchanged(t *testing.T) {
	t.Parallel()

	target, _, err := resolveTarget(validLiveTargetConfig(), liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	if target.AWS != nil || target.EKS != nil {
		t.Fatalf("target = %+v, want no AWS or EKS block", target)
	}
}

// TestResolveTargetEKSValidationMatrix proves the EKS and assume-role blocks
// fail closed: every malformed variant is rejected, and no rejection echoes the
// offending value because an operator value can be a pasted credential.
func TestResolveTargetEKSValidationMatrix(t *testing.T) {
	t.Parallel()

	cases := map[string]func(map[string]any){
		"eks without aws block":     func(c map[string]any) { delete(c, "aws") },
		"eks without region":        func(c map[string]any) { c["aws"].(map[string]any)["region"] = "  " },
		"eks blank cluster name":    func(c map[string]any) { c["eks"] = map[string]any{"cluster_name": " "} },
		"eks missing cluster name":  func(c map[string]any) { c["eks"] = map[string]any{} },
		"aws without eks":           func(c map[string]any) { delete(c, "eks") },
		"static_keys mode":          func(c map[string]any) { assumeRole(c)["mode"] = "static_keys" },
		"missing mode":              func(c map[string]any) { delete(assumeRole(c), "mode") },
		"user ARN":                  func(c map[string]any) { assumeRole(c)["role_arn"] = "arn:aws:iam::111122223333:user/bob" },
		"short account":             func(c map[string]any) { assumeRole(c)["role_arn"] = "arn:aws:iam::1111:role/x" },
		"empty role name":           func(c map[string]any) { assumeRole(c)["role_arn"] = "arn:aws:iam::111122223333:role/" },
		"blank role ARN":            func(c map[string]any) { assumeRole(c)["role_arn"] = " " },
		"blank external id":         func(c map[string]any) { assumeRole(c)["external_id"] = "   " },
		"missing external id":       func(c map[string]any) { delete(assumeRole(c), "external_id") },
		"unknown assume_role field": func(c map[string]any) { assumeRole(c)["secret_access_key"] = "SECRET-VALUE" },
		"unknown aws field":         func(c map[string]any) { c["aws"].(map[string]any)["access_key_id"] = "AKIASECRET" },
		"unknown eks field":         func(c map[string]any) { c["eks"].(map[string]any)["token"] = "SECRET-VALUE" },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			config := eksTargetConfig()
			mutate(config)
			_, _, err := resolveTarget(config, liveScopeID(t))
			if err == nil {
				t.Fatal("resolveTarget() error = nil, want fail-closed rejection")
			}
			for _, leaked := range []string{"SECRET", "AKIASECRET", "static_keys", "eshu-ops-qa-collector"} {
				if strings.Contains(err.Error(), leaked) {
					t.Fatalf("rejection %q echoes operator value %q", err, leaked)
				}
			}
		})
	}
	// Sanity: the unmutated base config is valid, so each failure above is
	// caused by its own mutation.
	if _, _, err := resolveTarget(eksTargetConfig(), liveScopeID(t)); err != nil {
		t.Fatalf("base EKS config error = %v", err)
	}
}

func assumeRole(config map[string]any) map[string]any {
	return config["aws"].(map[string]any)["assume_role"].(map[string]any)
}

// TestResolveTargetAcceptsGovCloudRoleARN proves the aws-us-gov partition
// matches the same role pattern as the AWS cloud collector.
func TestResolveTargetAcceptsGovCloudRoleARN(t *testing.T) {
	t.Parallel()

	config := eksTargetConfig()
	assumeRole(config)["role_arn"] = "arn:aws-us-gov:iam::111122223333:role/path/eshu-role"
	if _, _, err := resolveTarget(config, liveScopeID(t)); err != nil {
		t.Fatalf("resolveTarget() error = %v, want a GovCloud role accepted", err)
	}
}
