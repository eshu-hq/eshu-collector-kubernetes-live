// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/urlredact"
	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
)

// Provenance: ported from go/internal/collector/kuberneteslive/envelope.go at
// core commit 95dfc56ebb54. Import rewrites only:
//   - internal/facts Envelope/Ref/StableID -> local model.go/stable.go
//   - internal/facts/cloud kind/version consts -> kinds.go
//   - internal/urlredact -> redact subpackage
//   - sdk/go/factschema -> published factschema v0.1.0-rc.2 (same API)

// RelationshipObservation is the input for one kubernetes_live.relationship
// fact. From and To are durable object identities; the edge is directed
// From -> To.
type RelationshipObservation struct {
	ClusterID           string
	Type                RelationshipType
	From                ObjectIdentity
	To                  ObjectIdentity
	GenerationID        string
	CollectorInstanceID string
	FencingToken        int64
	ObservedAt          time.Time
	SourceURI           string
}

// WarningObservation is the input for one kubernetes_live.warning fact.
type WarningObservation struct {
	ClusterID           string
	Reason              string
	ResourceScope       string
	Message             string
	GenerationID        string
	CollectorInstanceID string
	FencingToken        int64
	ObservedAt          time.Time
	SourceURI           string
}

// NewRelationshipEnvelope builds the durable relationship fact for one directed
// edge between two live objects.
func NewRelationshipEnvelope(observation RelationshipObservation) (Envelope, error) {
	if strings.TrimSpace(string(observation.Type)) == "" {
		return Envelope{}, fmt.Errorf("relationship type must not be blank")
	}
	if err := observation.From.Validate(); err != nil {
		return Envelope{}, fmt.Errorf("relationship from identity: %w", err)
	}
	if err := observation.To.Validate(); err != nil {
		return Envelope{}, fmt.Errorf("relationship to identity: %w", err)
	}
	if err := validateBoundary(observation.GenerationID, observation.CollectorInstanceID, "relationship observation"); err != nil {
		return Envelope{}, err
	}
	fromID := observation.From.ObjectID()
	toID := observation.To.ObjectID()
	stableKey := stableID(KubernetesRelationshipFactKind, map[string]any{
		"from": fromID,
		"to":   toID,
		"type": string(observation.Type),
	})
	clusterID := strings.TrimSpace(observation.ClusterID)
	relationshipType := string(observation.Type)
	fromGroupVersionResource := observation.From.GroupVersionResource()
	toGroupVersionResource := observation.To.GroupVersionResource()
	payload, err := sdkfactschema.EncodeKubernetesLiveRelationship(kuberneteslivev1.Relationship{
		RelationshipType:         relationshipType,
		FromObjectID:             fromID,
		ToObjectID:               toID,
		ClusterID:                &clusterID,
		FromGroupVersionResource: &fromGroupVersionResource,
		ToGroupVersionResource:   &toGroupVersionResource,
		CorrelationAnchors:       []string{fromID, toID},
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode kubernetes_live.relationship payload: %w", err)
	}
	payload["collector_instance_id"] = observation.CollectorInstanceID
	return newEnvelope(
		observation.ClusterID,
		KubernetesRelationshipFactKind,
		KubernetesRelationshipSchemaVersion,
		stableKey,
		observation.GenerationID,
		observation.CollectorInstanceID,
		observation.FencingToken,
		observation.ObservedAt,
		observation.SourceURI,
		fromID+"->"+toID,
		payload,
	)
}

// NewWarningEnvelope builds the durable non-fatal warning fact.
func NewWarningEnvelope(observation WarningObservation) (Envelope, error) {
	reason := strings.TrimSpace(observation.Reason)
	if reason == "" {
		return Envelope{}, fmt.Errorf("warning reason must not be blank")
	}
	if err := validateBoundary(observation.GenerationID, observation.CollectorInstanceID, "warning observation"); err != nil {
		return Envelope{}, err
	}
	clusterID := strings.TrimSpace(observation.ClusterID)
	if clusterID == "" {
		return Envelope{}, fmt.Errorf("warning cluster_id must not be blank")
	}
	resourceScope := strings.TrimSpace(observation.ResourceScope)
	stableKey := stableID(KubernetesWarningFactKind, map[string]any{
		"cluster_id":     clusterID,
		"reason":         reason,
		"resource_scope": resourceScope,
	})
	message := sanitizeText(observation.Message)
	payload, err := sdkfactschema.EncodeKubernetesLiveWarning(kuberneteslivev1.Warning{
		Reason:             reason,
		ClusterID:          clusterID,
		ResourceScope:      &resourceScope,
		Message:            &message,
		CorrelationAnchors: []string{clusterID},
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode kubernetes_live.warning payload: %w", err)
	}
	payload["collector_instance_id"] = observation.CollectorInstanceID
	return newEnvelope(
		clusterID,
		KubernetesWarningFactKind,
		KubernetesWarningSchemaVersion,
		stableKey,
		observation.GenerationID,
		observation.CollectorInstanceID,
		observation.FencingToken,
		observation.ObservedAt,
		observation.SourceURI,
		reason+":"+resourceScope,
		payload,
	)
}

// valueBoundSafeKeys lists the SDK redaction-safe key names whose carve-out
// is bound to the value: env_from_secret and
// bearer_token_authentication_enabled admit only a bool, and http_tokens and
// imds_http_tokens admit only the IMDSv2 mode "required" or "optional".
// sdkcollector.IsSensitiveKeyName reports these names safe because it has no
// value context, but the result validator rejects an arbitrary label string
// under any of them. These are the SDK's redactionValueBoundKeys and
// redactionIMDSModeBoundKeys at the pinned eshu-sdk/collector version.
var valueBoundSafeKeys = map[string]struct{}{
	"env_from_secret":                     {},
	"bearer_token_authentication_enabled": {},
	"http_tokens":                         {},
	"imds_http_tokens":                    {},
}

// isUnsafeEmittedStringMapKey reports whether key must be dropped from an
// emitted label, selector, or annotation map: either the SDK classifies it as
// sensitive-shaped, or it is a value-bound SDK safe key (matched
// case-insensitively) whose string value the validator would reject.
func isUnsafeEmittedStringMapKey(key string) bool {
	if sdkcollector.IsSensitiveKeyName(key) {
		return true
	}
	_, bound := valueBoundSafeKeys[strings.ToLower(key)]
	return bound
}

// sortedStringMap copies a label, selector, or annotation map for emission,
// trimming keys and dropping every key isUnsafeEmittedStringMapKey reports.
// Ordinary keys such as secrets-store.csi.k8s.io/used or
// reconcile.external-secrets.io/created-by trip the SDK sensitive-name
// heuristic, and a value-bound safe name such as env_from_secret is admitted
// only for a bool or enum value; the result validator rejects either in a
// payload, which would fail the whole cluster snapshot. Selector matching
// reads the raw observation maps before encoding, so dropping a key here
// never changes which objects a selector matched. It returns nil when no safe
// key remains.
func sortedStringMap(input map[string]string) map[string]string {
	var output map[string]string
	for key, value := range input {
		key = strings.TrimSpace(key)
		if isUnsafeEmittedStringMapKey(key) {
			continue
		}
		if output == nil {
			output = make(map[string]string, len(input))
		}
		output[key] = value
	}
	return output
}

func newEnvelope(
	clusterID string,
	factKind string,
	schemaVersion string,
	stableKey string,
	generationID string,
	collectorInstanceID string,
	fencingToken int64,
	observedAt time.Time,
	sourceURI string,
	sourceRecordID string,
	payload map[string]any,
) (Envelope, error) {
	scopeID, err := ClusterScopeID(clusterID)
	if err != nil {
		return Envelope{}, err
	}
	return Envelope{
		FactID:           factID(factKind, stableKey, scopeID, generationID),
		ScopeID:          scopeID,
		GenerationID:     generationID,
		FactKind:         factKind,
		StableFactKey:    stableKey,
		SchemaVersion:    schemaVersion,
		CollectorKind:    CollectorKind,
		FencingToken:     fencingToken,
		SourceConfidence: SourceConfidenceReported,
		ObservedAt:       normalizedObservedAt(observedAt),
		Payload:          payload,
		SourceRef: Ref{
			SourceSystem:   CollectorKind,
			ScopeID:        scopeID,
			GenerationID:   generationID,
			FactKey:        stableKey,
			SourceURI:      sanitizeURL(sourceURI),
			SourceRecordID: sourceRecordID,
		},
	}, nil
}

func factID(factKind, stableFactKey, scopeID, generationID string) string {
	return stableID("KubernetesLiveFact", map[string]any{
		"fact_kind":       factKind,
		"generation_id":   generationID,
		"scope_id":        scopeID,
		"stable_fact_key": stableFactKey,
	})
}

func validateBoundary(generationID, collectorInstanceID, noun string) error {
	if strings.TrimSpace(generationID) == "" {
		return fmt.Errorf("%s generation_id must not be blank", noun)
	}
	if strings.TrimSpace(collectorInstanceID) == "" {
		return fmt.Errorf("%s collector_instance_id must not be blank", noun)
	}
	return nil
}

func normalizedObservedAt(observedAt time.Time) time.Time {
	if observedAt.IsZero() {
		return time.Now().UTC()
	}
	return observedAt.UTC()
}

// SanitizeSourceURI returns the credential-free form of an operator source
// URI, exactly as it lands on emitted fact refs: userinfo and
// sensitive-looking query keys dropped, and an unparseable or
// credential-bearing opaque value reduced to "". Callers that hash or log a
// source URI use it so a pasted credential never travels further than the
// activation config.
func SanitizeSourceURI(raw string) string {
	return sanitizeURL(raw)
}

func sanitizeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		// Fail closed: nothing can prove a string credential-free when it
		// cannot be taken apart.
		return ""
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		// Not hierarchical, so User can be nil with a credential in plain
		// sight (`svc:SECRET@host/x` keeps it in Opaque). Ask net/url about
		// the authority spelling and drop the value when it carries userinfo.
		if urlredact.CarriesUserinfo(trimmed) {
			return ""
		}
		return trimmed
	}
	parsed.User = nil
	query := parsed.Query()
	for key := range query {
		if isSensitiveQueryKey(key) {
			query.Del(key)
		}
	}
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

func sanitizeText(input string) string {
	return sensitiveURLPattern.ReplaceAllStringFunc(input, sanitizeURL)
}

func isSensitiveQueryKey(key string) bool {
	switch strings.ToLower(strings.TrimSpace(key)) {
	case "access_token", "api_key", "apikey", "auth", "authorization", "jwt",
		"key", "password", "passwd", "secret", "sig", "signature", "token":
		return true
	default:
		return false
	}
}

// NormalizeCRIImageID normalizes a CRI container runtime ImageID string into the
// bare repo@sha256:<digest> form. It strips any container runtime scheme prefix
// (e.g. docker-pullable://, docker://, cri-o://) and returns only values that
// parse to a repository@sha256:digest form. A bare sha256: digest with no
// repository, a tag reference, or an unparseable string returns "".
//
// Kubernetes publishes the CRI-resolved digest at
// pod.Status.ContainerStatuses[].ImageID (and InitContainerStatuses) for every
// container, even for tag-referenced images, in forms like
// docker-pullable://repo@sha256:... or bare repo@sha256:... .
//
// The normalization mirrors the reducer's parseContainerImageRef semantics so
// the resolved digest is joinable against the source digest index: the scheme
// prefix is stripped, then the remainder is checked for the @sha256:<hex>
// pattern; if the part before the @ contains no repository (bare sha256:), the
// value is unjoinable and returns "".
func NormalizeCRIImageID(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	// Strip any scheme:// prefix (docker-pullable://, docker://, cri-o://, etc.).
	if idx := strings.Index(trimmed, "://"); idx >= 0 {
		trimmed = trimmed[idx+3:]
	}
	trimmed = strings.TrimSpace(trimmed)
	if trimmed == "" {
		return ""
	}
	// Only accept repo@sha256:<digest> forms. Mirror parseContainerImageRef:
	// split on "@" and require the digest part to start with "sha256:".
	before, digest, ok := strings.Cut(trimmed, "@")
	if !ok || !strings.HasPrefix(digest, "sha256:") {
		return ""
	}
	// The part before "@" must be non-empty (a bare sha256: has no repository
	// and is not joinable).
	repo := strings.Trim(strings.TrimSpace(before), "/")
	if repo == "" {
		return ""
	}
	return repo + "@" + digest
}
