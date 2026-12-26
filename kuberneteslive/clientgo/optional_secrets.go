// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// External Secrets Operator ExternalSecrets and Secrets Store CSI
// SecretProviderClasses. Only references are read: remote key paths,
// properties, versions, Secret data key NAMES, store names, and target
// Secret NAMES. spec.target.template, dataFrom.find patterns, and every
// SecretProviderClass parameter other than the object lists are never read.
// An ExternalSecret's provider is resolved afterwards from the stores it
// names (optional_stores.go).

func (r *optionalRun) collectExternalSecrets(ctx context.Context) error {
	family := familyExternalSecrets
	return r.list(ctx, family, func(version string, item *unstructured.Unstructured) {
		meta := unstructuredMeta(family.group, version, family.resource, item)
		r.out.ExternalSecrets = append(r.out.ExternalSecrets, externalSecretObject(meta, item.Object))
		r.queueProviderResolution(len(r.out.ExternalSecrets)-1, meta.Namespace, item.Object)
	})
}

func (r *optionalRun) collectSecretProviderClasses(ctx context.Context) error {
	family := familySecretProviderClasses
	return r.list(ctx, family, func(version string, item *unstructured.Unstructured) {
		meta := unstructuredMeta(family.group, version, family.resource, item)
		r.out.ExternalSecrets = append(r.out.ExternalSecrets, secretProviderClassObject(meta, item.Object))
	})
}

// externalSecretObject maps one ExternalSecret. The target Secret name
// defaults to metadata.name, and the store kind to SecretStore, as the
// operator does.
func externalSecretObject(meta kuberneteslive.ObjectMeta, obj map[string]any) kuberneteslive.ExternalSecretObject {
	target := strings.TrimSpace(nestedString(obj, "spec", "target", "name"))
	if target == "" {
		target = meta.Name
	}
	storeName := nestedString(obj, "spec", "secretStoreRef", "name")
	storeKind := nestedString(obj, "spec", "secretStoreRef", "kind")
	if storeKind == "" && storeName != "" {
		storeKind = "SecretStore"
	}
	var refs []kuberneteslive.ExternalSecretRemoteRefSummary
	for _, data := range nestedMaps(obj, "spec", "data") {
		refs = append(refs, kuberneteslive.ExternalSecretRemoteRefSummary{
			RemoteKey: nestedString(data, "remoteRef", "key"),
			Property:  nestedString(data, "remoteRef", "property"),
			Version:   nestedString(data, "remoteRef", "version"),
			SecretKey: nestedString(data, "secretKey"),
		})
	}
	for _, dataFrom := range nestedMaps(obj, "spec", "dataFrom") {
		if extract := nestedMap(dataFrom, "extract"); extract != nil {
			refs = append(refs, kuberneteslive.ExternalSecretRemoteRefSummary{
				RemoteKey: nestedString(extract, "key"),
				Property:  nestedString(extract, "property"),
				Version:   nestedString(extract, "version"),
			})
		}
	}
	return kuberneteslive.ExternalSecretObject{
		Meta:             meta,
		SourceKind:       kuberneteslivev1.ExternalSecretSourceKindExternalSecret,
		TargetSecretName: target,
		SecretNames:      []string{target},
		StoreName:        storeName,
		StoreKind:        storeKind,
		RemoteRefs:       refs,
		RefreshInterval:  nestedString(obj, "spec", "refreshInterval"),
		SyncStatus:       conditionReason(obj, "Ready"),
	}
}

// secretProviderClassObject maps one SecretProviderClass. Every
// secretObjects[].secretName is a Secret the CSI driver syncs; the fact's
// TargetSecretName is set only when exactly one is declared, because the
// schema field is single-valued and picking one of several would misstate
// the binding. All of them still feed inferred secret_metadata.
func secretProviderClassObject(meta kuberneteslive.ObjectMeta, obj map[string]any) kuberneteslive.ExternalSecretObject {
	var secretNames []string
	keysByObject := map[string][]string{}
	for _, secretObject := range nestedMaps(obj, "spec", "secretObjects") {
		if name := strings.TrimSpace(nestedString(secretObject, "secretName")); name != "" {
			secretNames = append(secretNames, name)
		}
		for _, data := range nestedMaps(secretObject, "data") {
			objectName := nestedString(data, "objectName")
			if key := nestedString(data, "key"); objectName != "" && key != "" {
				keysByObject[objectName] = append(keysByObject[objectName], key)
			}
		}
	}
	secretNames = uniqueSorted(secretNames)
	target := ""
	if len(secretNames) == 1 {
		target = secretNames[0]
	}
	parameters := nestedMap(obj, "spec", "parameters")
	var refs []kuberneteslive.ExternalSecretRemoteRefSummary
	for _, object := range providerObjects(parameters) {
		remoteKey := firstNonBlank(object["secretPath"], object["objectName"], object["resourceName"])
		if remoteKey == "" {
			continue
		}
		alias := firstNonBlank(object["objectAlias"], object["objectName"], object["path"], object["fileName"])
		base := kuberneteslive.ExternalSecretRemoteRefSummary{RemoteKey: remoteKey, Property: object["secretKey"], Version: object["objectVersion"]}
		keys := uniqueSorted(keysByObject[alias])
		if len(keys) == 0 {
			refs = append(refs, base)
			continue
		}
		for _, key := range keys {
			ref := base
			ref.SecretKey = key
			refs = append(refs, ref)
		}
	}
	return kuberneteslive.ExternalSecretObject{
		Meta:             meta,
		SourceKind:       kuberneteslivev1.ExternalSecretSourceKindSecretProviderClass,
		TargetSecretName: target,
		SecretNames:      secretNames,
		Provider:         nestedString(obj, "spec", "provider"),
		RemoteRefs:       refs,
	}
}

// providerObjectFields are the only object-list fields read from
// SecretProviderClass parameters: remote names and paths, versions, the
// selected key, and the mounted alias. Provider auth parameters are never
// read.
var providerObjectFields = []string{"secretPath", "objectName", "resourceName", "objectVersion", "secretKey", "objectAlias", "path", "fileName"}

// providerObjects parses the provider object lists: "objects" (AWS, Vault,
// and Azure, whose list may be nested as an "array" of YAML documents) and
// "secrets" (GCP). A value that does not parse yields no references, never
// an error: the parameters are free-form provider strings.
func providerObjects(parameters map[string]any) []map[string]string {
	var out []map[string]string
	for _, param := range []string{"objects", "secrets"} {
		raw, _ := parameters[param].(string)
		if strings.TrimSpace(raw) == "" {
			continue
		}
		var decoded any
		if err := yaml.Unmarshal([]byte(raw), &decoded); err != nil {
			continue
		}
		out = append(out, providerObjectList(decoded, 0)...)
	}
	return out
}

// providerObjectList flattens a decoded provider object list. Azure nests the
// list under "array" as YAML strings; depth bounds that recursion.
func providerObjectList(decoded any, depth int) []map[string]string {
	if depth > 2 {
		return nil
	}
	switch typed := decoded.(type) {
	case []any:
		var out []map[string]string
		for _, element := range typed {
			switch item := element.(type) {
			case map[string]any:
				out = append(out, providerObjectStrings(item))
			case string:
				var nested any
				if yaml.Unmarshal([]byte(item), &nested) == nil {
					out = append(out, providerObjectList([]any{nested}, depth+1)...)
				}
			}
		}
		return out
	case map[string]any:
		if array, ok := typed["array"]; ok {
			return providerObjectList(array, depth+1)
		}
		return []map[string]string{providerObjectStrings(typed)}
	}
	return nil
}

// providerObjectStrings keeps only providerObjectFields with string values.
func providerObjectStrings(item map[string]any) map[string]string {
	out := make(map[string]string, len(providerObjectFields))
	for _, field := range providerObjectFields {
		if value, ok := item[field].(string); ok {
			out[field] = strings.TrimSpace(value)
		}
	}
	return out
}

// firstNonBlank returns the first non-blank trimmed value.
func firstNonBlank(values ...string) string {
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			return value
		}
	}
	return ""
}

// uniqueSorted trims, drops blanks, deduplicates, and sorts values.
func uniqueSorted(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if _, dup := seen[value]; dup || value == "" {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}
