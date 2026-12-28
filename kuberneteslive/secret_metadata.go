// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"context"
	"fmt"
	"sort"
	"strings"

	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
)

// Secret metadata seam (eshu-hq/eshu-collector-kubernetes-live#39).
//
// The collector never lists or reads Secrets: the Client interface has no
// Secret method and the client-go adapter never calls the Secrets API. A
// kubernetes_live.secret_metadata fact is instead derived from references the
// snapshot already observed (pod and pod-template secret refs, Ingress TLS
// secret names). The builder hands every reference to a SecretMetadataProvider
// and encodes what it returns.
//
// The seam is deliberately "references in, metadata records out" so that:
//   - optional CRD providers (such as ExternalSecret target secrets) feed more
//     SecretReference values into the same pass, and
//   - a future opt-in live-metadata provider can replace
//     InferredSecretMetadataProvider without changing the fact schema, the
//     object ID, or any caller.

// SecretReference is one observed pointer from a live object to a Secret by
// name. It never carries Secret contents.
type SecretReference struct {
	// Namespace is the Secret's namespace (the referencing object's own
	// namespace: Kubernetes Secret references never cross namespaces).
	Namespace string
	// Name is the referenced Secret name.
	Name string
	// ReferencedByObjectID is the object_id of the referencing object.
	ReferencedByObjectID string
}

// SecretMetadataRecord is the metadata-only view of one Secret a provider
// reports. It has no field that could hold a Secret value.
type SecretMetadataRecord struct {
	Namespace string
	Name      string
	// UID is the Secret metadata.uid; empty for an inferred record.
	UID string
	// ObservationSource is kuberneteslivev1.SecretObservationSourceInferredRef
	// or kuberneteslivev1.SecretObservationSourceLiveMetadata.
	ObservationSource string
	// SecretType, DataKeys, Immutable, and Labels are live-metadata fields;
	// an inferred record leaves them empty so "not read" is never mistaken for
	// "observed empty".
	SecretType            string
	DataKeys              []string
	Immutable             *bool
	Labels                map[string]string
	ReferencedByObjectIDs []string
}

// SecretMetadataProvider turns observed Secret references into Secret
// metadata records for one cluster snapshot.
type SecretMetadataProvider interface {
	SecretMetadata(ctx context.Context, target ClusterTarget, refs []SecretReference) ([]SecretMetadataRecord, error)
}

// secretMetadataKey identifies a Secret by its trimmed (namespace, name).
// A struct key, unlike a "namespace/name" join, cannot collide when either
// part contains a slash.
type secretMetadataKey struct{ namespace, name string }

// InferredSecretMetadataProvider is the default provider. It makes no API
// call: it groups references by (namespace, name) and reports one
// inferred_ref record per referenced Secret.
type InferredSecretMetadataProvider struct{}

// SecretMetadata groups refs into one inferred record per referenced Secret,
// with sorted, deduplicated referencing object IDs. Records are returned in
// (namespace, name) order.
func (InferredSecretMetadataProvider) SecretMetadata(
	_ context.Context,
	_ ClusterTarget,
	refs []SecretReference,
) ([]SecretMetadataRecord, error) {
	grouped := make(map[secretMetadataKey]*SecretMetadataRecord)
	keys := make([]secretMetadataKey, 0)
	for _, ref := range refs {
		namespace := strings.TrimSpace(ref.Namespace)
		name := strings.TrimSpace(ref.Name)
		if namespace == "" || name == "" {
			continue
		}
		key := secretMetadataKey{namespace: namespace, name: name}
		record, ok := grouped[key]
		if !ok {
			record = &SecretMetadataRecord{
				Namespace:         namespace,
				Name:              name,
				ObservationSource: kuberneteslivev1.SecretObservationSourceInferredRef,
			}
			grouped[key] = record
			keys = append(keys, key)
		}
		record.ReferencedByObjectIDs = append(record.ReferencedByObjectIDs, ref.ReferencedByObjectID)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].namespace != keys[j].namespace {
			return keys[i].namespace < keys[j].namespace
		}
		return keys[i].name < keys[j].name
	})
	records := make([]SecretMetadataRecord, 0, len(keys))
	for _, key := range keys {
		record := grouped[key]
		record.ReferencedByObjectIDs = sortedUniqueStrings(record.ReferencedByObjectIDs)
		records = append(records, *record)
	}
	return records, nil
}

// SecretObjectID returns the deterministic object_id of a Secret in
// (cluster_id, namespace, name), with the fixed ""/v1/secrets resource and no
// UID. Every provider must key Secret facts on it, so an inferred and a live
// observation of the same Secret name share one object_id.
func SecretObjectID(clusterID, namespace, name string) string {
	return ObjectIdentity{
		ClusterID: clusterID,
		Version:   "v1",
		Resource:  "secrets",
		Namespace: namespace,
		Name:      name,
	}.ObjectID()
}

// secretsGroupVersionResource is the GVR label of every Secret fact.
const secretsGroupVersionResource = "core/v1/secrets"

// NewSecretMetadataEnvelope builds the kubernetes_live.secret_metadata fact
// for one provider record.
func NewSecretMetadataEnvelope(fc ObjectFactContext, record SecretMetadataRecord) (Envelope, error) {
	clusterID := strings.TrimSpace(fc.ClusterID)
	namespace := strings.TrimSpace(record.Namespace)
	name := strings.TrimSpace(record.Name)
	if clusterID == "" || namespace == "" || name == "" {
		return Envelope{}, fmt.Errorf("secret metadata requires cluster_id, namespace, and name")
	}
	source := strings.TrimSpace(record.ObservationSource)
	switch source {
	case kuberneteslivev1.SecretObservationSourceInferredRef, kuberneteslivev1.SecretObservationSourceLiveMetadata:
	default:
		return Envelope{}, fmt.Errorf("secret metadata observation_source %q is not inferred_ref or live_metadata", source)
	}
	if err := validateBoundary(fc.GenerationID, fc.CollectorInstanceID, "secret metadata observation"); err != nil {
		return Envelope{}, err
	}
	objectID := SecretObjectID(clusterID, namespace, name)
	gvr := secretsGroupVersionResource
	payload, err := sdkfactschema.EncodeKubernetesLiveSecretMetadata(kuberneteslivev1.SecretMetadata{
		ObjectID:              objectID,
		ClusterID:             &clusterID,
		Namespace:             &namespace,
		Name:                  &name,
		UID:                   optionalString(record.UID),
		GroupVersionResource:  &gvr,
		ObservationSource:     source,
		SecretType:            optionalString(record.SecretType),
		DataKeys:              sortedUniqueStrings(record.DataKeys),
		ReferencedByObjectIDs: sortedUniqueStrings(record.ReferencedByObjectIDs),
		Immutable:             record.Immutable,
		Labels:                sortedStringMap(record.Labels),
		CorrelationAnchors:    []string{objectID},
	})
	if err != nil {
		return Envelope{}, fmt.Errorf("encode %s payload: %w", KubernetesSecretMetadataFactKind, err)
	}
	return fc.wrap(clusterID, KubernetesSecretMetadataFactKind, objectID, payload)
}

// addSecretReferences records the Secret names one object references. A blank
// name (an empty optional reference) points at no Secret and is skipped, so
// no provider ever receives it.
func (b *generationBuilder) addSecretReferences(referrer ObjectIdentity, names []string) {
	objectID := referrer.ObjectID()
	for _, name := range names {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		b.secretRefs = append(b.secretRefs, SecretReference{
			Namespace:            referrer.Namespace,
			Name:                 name,
			ReferencedByObjectID: objectID,
		})
	}
}

// emitSecretMetadata runs the provider over every reference the snapshot
// observed and appends one fact per distinct (namespace, name), in object_id
// order so emission order does not depend on the provider.
func (b *generationBuilder) emitSecretMetadata(ctx context.Context) error {
	provider := b.source.secretMetadataProvider()
	records, err := provider.SecretMetadata(ctx, b.target, b.secretRefs)
	if err != nil {
		return fmt.Errorf("secret metadata provider: %w", err)
	}
	fc := b.factContext()
	records = mergeSecretMetadataRecords(records)
	envelopes := make([]Envelope, 0, len(records))
	for _, record := range records {
		envelope, err := NewSecretMetadataEnvelope(fc, record)
		if err != nil {
			return err
		}
		envelopes = append(envelopes, envelope)
	}
	sort.SliceStable(envelopes, func(i, j int) bool { return envelopes[i].StableFactKey < envelopes[j].StableFactKey })
	for _, envelope := range envelopes {
		b.append(ctx, envelope)
	}
	return nil
}

// mergeSecretMetadataRecords collapses records that name the same Secret
// (trimmed namespace and name) into one, so a provider that reports a Secret
// twice cannot emit two facts with one object_id. Referencing object IDs are
// unioned. A live_metadata record outranks an inferred_ref one for the
// remaining fields; between records of equal rank the first one wins.
// Records keep their first-seen order; emission sorts by object_id after.
func mergeSecretMetadataRecords(records []SecretMetadataRecord) []SecretMetadataRecord {
	index := make(map[secretMetadataKey]int, len(records))
	merged := make([]SecretMetadataRecord, 0, len(records))
	for _, record := range records {
		record.Namespace = strings.TrimSpace(record.Namespace)
		record.Name = strings.TrimSpace(record.Name)
		key := secretMetadataKey{namespace: record.Namespace, name: record.Name}
		at, seen := index[key]
		if !seen {
			index[key] = len(merged)
			merged = append(merged, record)
			continue
		}
		refs := append(append([]string(nil), merged[at].ReferencedByObjectIDs...), record.ReferencedByObjectIDs...)
		if isLiveSecretRecord(record) && !isLiveSecretRecord(merged[at]) {
			merged[at] = record
		}
		merged[at].ReferencedByObjectIDs = sortedUniqueStrings(refs)
	}
	return merged
}

func isLiveSecretRecord(record SecretMetadataRecord) bool {
	return strings.TrimSpace(record.ObservationSource) == kuberneteslivev1.SecretObservationSourceLiveMetadata
}

// secretMetadataProvider returns the configured provider, or the inferred
// default when the Source leaves it unset.
func (s *Source) secretMetadataProvider() SecretMetadataProvider {
	if s != nil && s.SecretMetadata != nil {
		return s.SecretMetadata
	}
	return InferredSecretMetadataProvider{}
}
