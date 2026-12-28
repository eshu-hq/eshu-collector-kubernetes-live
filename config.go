// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// targetJSON is one Kubernetes cluster target in the activation config. It
// keeps the emission core's ClusterTarget shape (snake_case keys) so
// activations move unchanged: cluster identity is operator-declared and
// stable across API server URL changes, and credentials never travel inline
// (cluster auth resolves from the process environment behind the client
// factory seam).
type targetJSON struct {
	ClusterID string `json:"cluster_id"`
	// DisplayName is optional operator-facing metadata.
	DisplayName string `json:"display_name"`
	// Provider is optional metadata such as eks, gke, aks, or kind.
	Provider string `json:"provider"`
	// GCPWorkloadPool is the GKE Workload Identity pool. When set,
	// ServiceAccount iam.gke.io/gcp-service-account annotations can emit
	// redaction-safe GCP Workload Identity binding facts.
	GCPWorkloadPool string `json:"gcp_workload_pool"`
	// Environment is optional operator-declared environment metadata.
	Environment string `json:"environment"`
	// FencingToken orders generations for idempotent commit and replay. The
	// claim fencing token wins when present; this is the fallback.
	FencingToken int64 `json:"fencing_token"`
	// SourceURI is a non-sensitive descriptor of the source, recorded on the
	// fact ref after sanitization. The host validator requires a source URI
	// on every fact, so a blank one fails fast instead of emitting facts the
	// host must reject.
	SourceURI string `json:"source_uri"`

	// Limits bounds one claim's emission for this target. It accepts the
	// snake_case keys of the activation file and the camelCase keys the
	// host forwards verbatim; every non-positive field falls back to the
	// top-level envelope value, then the handler value, then the built-in
	// default.
	Limits ResourceUse `json:"limits"`

	// AWS is the optional AWS identity for an EKS target: the region and an
	// optional central cross-account role. Credentials never appear here.
	AWS *awsJSON `json:"aws"`
	// EKS marks the target as an Amazon EKS cluster reached through
	// STS-presigned bearer tokens. It requires AWS.
	EKS *eksJSON `json:"eks"`

	// PlatformResources switches the platform controller families (argocd,
	// crossplane, karpenter, grafana) on or off. All default to on.
	PlatformResources *platformResourcesJSON `json:"platform_resources"`
}

// awsJSON is the aws block of a target.
type awsJSON struct {
	Region     string          `json:"region"`
	AssumeRole *assumeRoleJSON `json:"assume_role"`
}

// assumeRoleJSON is the aws.assume_role block. It mirrors the AWS cloud
// collector's central_assume_role shape so one role serves both collectors.
type assumeRoleJSON struct {
	Mode       string `json:"mode"`
	RoleARN    string `json:"role_arn"`
	ExternalID string `json:"external_id"`
}

// eksJSON is the eks block of a target.
type eksJSON struct {
	ClusterName string `json:"cluster_name"`
}

// centralAssumeRoleMode is the only supported assume_role mode. Static keys
// are rejected: credentials are never inline.
const centralAssumeRoleMode = "central_assume_role"

// roleARNPattern admits only IAM role ARNs in the aws and aws-us-gov
// partitions (the AWS cloud collector's pattern): no user, policy, or
// malformed ARN can reach an AssumeRole call.
var roleARNPattern = regexp.MustCompile(`^arn:(aws|aws-us-gov):iam::([0-9]{12}):role/(.+)$`)

// hostKeyPrefix marks the top-level SDK request config keys the
// component-extension host mints per claim (host_github_app_token today).
// The host owns these credentials: only the minted value crosses the stdio
// boundary, and static activation config must not define them. This satellite
// neither reads nor spends them (cluster auth stays behind the client factory
// seam), so they are accepted and ignored; their values never reach an error,
// a log, or a status. The prefix keeps the decoder tolerant of future
// host-minted keys while staying fail-closed for genuinely unknown keys,
// which can be a pasted credential.
const hostKeyPrefix = "host_"

// cassetteRef is a validated cassette replay selection: the operator-owned
// path of a pre-recorded cassette file whose one scope the claim replays.
// Replay is credential-free and needs no cluster backend.
type cassetteRef struct {
	Path string
}

// decodeCassetteRef extracts the cassette replay selection from the
// activation config. It reports false when the config carries no cassette_file
// key and the caller must take the live path. A blank or non-string path
// fails closed, and so does any live target key beside the cassette key:
// replay and live targets are mutually exclusive, so a mixed config is a
// mistake rather than a fallback order. Only the top-level limits envelope
// and host-minted host_* keys may sit beside cassette_file.
func decodeCassetteRef(raw map[string]any) (cassetteRef, bool, error) {
	if raw == nil {
		return cassetteRef{}, false, nil
	}
	value, ok := raw["cassette_file"]
	if !ok {
		return cassetteRef{}, false, nil
	}
	path, ok := value.(string)
	if !ok || strings.TrimSpace(path) == "" {
		return cassetteRef{}, false, fmt.Errorf("cassette_file must be a non-empty path")
	}
	for key := range raw {
		switch key {
		case "cassette_file", "limits":
		default:
			if strings.HasPrefix(key, hostKeyPrefix) {
				continue
			}
			return cassetteRef{}, false, fmt.Errorf("cassette replay cannot be combined with live target keys")
		}
	}
	return cassetteRef{Path: strings.TrimSpace(path)}, true, nil
}

// resolveTarget decodes the activation config and returns the cluster target
// whose scope ID matches the claim, plus that target's limits. The config is
// either one target object or {"targets":[...]} with the host envelope: an
// optional top-level limits object (snake_case or camelCase) and host-minted
// host_* keys. The matched target's own bounds win where set; the top-level
// envelope fills the gaps, then the handler bounds, then the built-in
// defaults. Every target requires a scope match, including a lone target, so
// a mismatched lone target is rejected at config decode instead of being
// scanned.
func resolveTarget(raw map[string]any, scopeID string) (kuberneteslive.ClusterTarget, ResourceUse, error) {
	targets, topLimits, err := decodeTargets(raw)
	if err != nil {
		return kuberneteslive.ClusterTarget{}, ResourceUse{}, err
	}
	if len(targets) == 0 {
		return kuberneteslive.ClusterTarget{}, ResourceUse{}, fmt.Errorf("collector configuration requires at least one target")
	}

	for i, target := range targets {
		mapped, err := mapTarget(target)
		if err != nil {
			return kuberneteslive.ClusterTarget{}, ResourceUse{}, fmt.Errorf("targets[%d]: %w", i, err)
		}
		scope, err := scopeIDFor(mapped)
		if err != nil {
			return kuberneteslive.ClusterTarget{}, ResourceUse{}, fmt.Errorf("targets[%d]: %w", i, err)
		}
		if scope == scopeID {
			return mapped, target.Limits.overlay(topLimits), nil
		}
	}
	return kuberneteslive.ClusterTarget{}, ResourceUse{}, fmt.Errorf("no configured target matches scope_id %q", scopeID)
}

// decodeTargets decodes the activation config into its cluster targets plus
// the top-level host envelope limits. The config is either one target object
// or {"targets":[...]} carrying the envelope the component-extension host
// forwards verbatim: an optional top-level limits object and host-minted
// host_* keys, both accepted (the token ignored). Unknown keys still fail
// closed: the rejection never names the key, because an operator key can be
// a pasted credential.
func decodeTargets(raw map[string]any) ([]targetJSON, ResourceUse, error) {
	if raw == nil {
		return nil, ResourceUse{}, fmt.Errorf("collector configuration is required")
	}
	decode := func(cleaned map[string]any, target any) error {
		encoded, err := json.Marshal(cleaned)
		if err != nil {
			return err
		}
		decoder := json.NewDecoder(bytes.NewReader(encoded))
		decoder.DisallowUnknownFields()
		return decoder.Decode(target)
	}
	if _, ok := raw["targets"]; ok {
		topLimits, err := decodeTopLevelLimits(raw["limits"])
		if err != nil {
			return nil, ResourceUse{}, err
		}
		var decoded struct {
			Targets []targetJSON `json:"targets"`
		}
		if err := decode(withoutHostKeys(raw, "limits"), &decoded); err != nil {
			return nil, ResourceUse{}, fmt.Errorf("decode collector configuration targets: %s", decodeReason(err))
		}
		return decoded.Targets, topLimits, nil
	}
	var single targetJSON
	if err := decode(withoutHostKeys(raw), &single); err != nil {
		return nil, ResourceUse{}, fmt.Errorf("decode collector configuration: %s", decodeReason(err))
	}
	return []targetJSON{single}, ResourceUse{}, nil
}

// decodeTopLevelLimits parses the host envelope's top-level limits object in
// either key spelling. A missing key stays zero so the handler bounds apply;
// anything else must be the four documented budget bounds.
func decodeTopLevelLimits(value any) (ResourceUse, error) {
	if value == nil {
		return ResourceUse{}, nil
	}
	bounds, ok := value.(map[string]any)
	if !ok {
		return ResourceUse{}, fmt.Errorf("decode collector configuration limits: field limits has the wrong type")
	}
	encoded, err := json.Marshal(bounds)
	if err != nil {
		return ResourceUse{}, fmt.Errorf("decode collector configuration limits: malformed JSON")
	}
	var limits ResourceUse
	if err := json.Unmarshal(encoded, &limits); err != nil {
		return ResourceUse{}, fmt.Errorf("decode collector configuration limits: %s", decodeReason(err))
	}
	return limits, nil
}

// withoutHostKeys returns a copy of the top-level config without the named
// host envelope keys and the host-minted host_* keys, so strict decoding stays
// fail-closed for genuinely unknown keys while tolerating the documented
// host envelope. Values are never inspected or echoed.
func withoutHostKeys(raw map[string]any, keys ...string) map[string]any {
	skip := map[string]struct{}{}
	for _, key := range keys {
		skip[key] = struct{}{}
	}
	cleaned := make(map[string]any, len(raw))
	for key, value := range raw {
		if _, ok := skip[key]; ok {
			continue
		}
		if strings.HasPrefix(key, hostKeyPrefix) {
			continue
		}
		cleaned[key] = value
	}
	return cleaned
}

// scopeIDFor returns the durable scope ID for one mapped cluster target.
func scopeIDFor(target kuberneteslive.ClusterTarget) (string, error) {
	return kuberneteslive.ClusterScopeID(target.ClusterID)
}

// fencingToken parses the claim fencing token. Empty stays zero; anything
// else must be an integer, because the snapshot stamps it on every fact
// boundary.
func fencingToken(raw string) (int64, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	token, err := strconv.ParseInt(trimmed, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("claim fencing_token %q is not an integer", raw)
	}
	return token, nil
}

func mapTarget(target targetJSON) (kuberneteslive.ClusterTarget, error) {
	clusterID := strings.TrimSpace(target.ClusterID)
	if clusterID == "" {
		return kuberneteslive.ClusterTarget{}, fmt.Errorf("cluster_id is required")
	}
	// The host validator requires a source URI on every fact; fail fast on a
	// blank one instead of emitting facts the host must reject.
	if strings.TrimSpace(target.SourceURI) == "" {
		return kuberneteslive.ClusterTarget{}, fmt.Errorf("source_uri is required")
	}
	awsTarget, eksTarget, err := mapEKS(target)
	if err != nil {
		return kuberneteslive.ClusterTarget{}, err
	}
	managedResources, err := target.PlatformResources.crossplaneManagedResources()
	if err != nil {
		return kuberneteslive.ClusterTarget{}, err
	}
	return kuberneteslive.ClusterTarget{
		ClusterID:       clusterID,
		DisplayName:     strings.TrimSpace(target.DisplayName),
		Provider:        strings.TrimSpace(target.Provider),
		GCPWorkloadPool: strings.TrimSpace(target.GCPWorkloadPool),
		Environment:     strings.TrimSpace(target.Environment),
		FencingToken:    target.FencingToken,
		SourceURI:       strings.TrimSpace(target.SourceURI),
		AWS:             awsTarget,
		EKS:             eksTarget,

		DisabledPlatformFamilies:   target.PlatformResources.disabled(),
		CrossplaneManagedResources: managedResources,
	}, nil
}

// mapEKS validates and maps the optional aws and eks blocks. A target with
// neither keeps the environment-resolved in_cluster or kubeconfig auth. The
// two blocks travel together: eks needs aws.region to sign tokens and find
// the cluster, and aws without eks has no cluster to read. Rejections name
// the config path, never the offending value, because an operator value can
// be a pasted credential.
func mapEKS(target targetJSON) (*kuberneteslive.AWSTarget, *kuberneteslive.EKSTarget, error) {
	if target.AWS == nil && target.EKS == nil {
		return nil, nil, nil
	}
	if target.EKS == nil {
		return nil, nil, fmt.Errorf("aws requires an eks block")
	}
	clusterName := strings.TrimSpace(target.EKS.ClusterName)
	if clusterName == "" {
		return nil, nil, fmt.Errorf("eks.cluster_name is required")
	}
	if target.AWS == nil {
		return nil, nil, fmt.Errorf("eks requires an aws block")
	}
	region := strings.TrimSpace(target.AWS.Region)
	if region == "" {
		return nil, nil, fmt.Errorf("aws.region is required for an eks target")
	}
	assume, err := mapAssumeRole(target.AWS.AssumeRole)
	if err != nil {
		return nil, nil, err
	}
	return &kuberneteslive.AWSTarget{Region: region, AssumeRole: assume},
		&kuberneteslive.EKSTarget{ClusterName: clusterName}, nil
}

// mapAssumeRole validates the optional central assume-role block with the AWS
// cloud collector's rules: only central_assume_role, only an IAM role ARN
// with a non-empty role name, and a required external ID.
func mapAssumeRole(raw *assumeRoleJSON) (*kuberneteslive.AWSAssumeRole, error) {
	if raw == nil {
		return nil, nil
	}
	if raw.Mode != centralAssumeRoleMode {
		return nil, fmt.Errorf("aws.assume_role.mode must be %s", centralAssumeRoleMode)
	}
	roleARN := strings.TrimSpace(raw.RoleARN)
	match := roleARNPattern.FindStringSubmatch(roleARN)
	if match == nil || strings.TrimSpace(match[3]) == "" {
		return nil, fmt.Errorf("aws.assume_role.role_arn must be an IAM role ARN")
	}
	externalID := strings.TrimSpace(raw.ExternalID)
	if externalID == "" {
		return nil, fmt.Errorf("aws.assume_role.external_id is required")
	}
	return &kuberneteslive.AWSAssumeRole{Mode: raw.Mode, RoleARN: roleARN, ExternalID: externalID}, nil
}

// decodeReason keeps a JSON decode failure to its reason without echoing
// decoded values. An unknown key is reported without its name: the key comes
// from the operator or the host and can be a pasted credential, and the
// standard library's message would quote it.
func decodeReason(err error) string {
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.Is(err, errLimitsUnknownField):
		return "unknown field"
	case errors.As(err, &typeErr):
		return "field " + typeErr.Field + " has the wrong type"
	case strings.HasPrefix(err.Error(), "json: unknown field"):
		return "unknown field"
	case strings.HasPrefix(err.Error(), "field "):
		// The flexible limits decoder's bounded rejections name only
		// fixed-vocabulary fields, never values.
		return err.Error()
	default:
		return "malformed JSON"
	}
}
