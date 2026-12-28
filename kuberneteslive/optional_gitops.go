// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"net/url"
	"strings"

	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/redact"
)

// NewGitOpsApplicationEnvelope builds the kubernetes_live.gitops_application
// fact. RepoURL and DestinationServer pass redact.RepoURL, which strips
// userinfo, the whole query string, the fragment, and path matrix parameters,
// so an embedded token never reaches a fact. Chart passes it too, always: a
// Flux HelmRelease chart can be an `oci://` reference, a bare registry path,
// or an encoded `%40` userinfo shape, and a bare chart name (`redis`,
// `./charts/redis`) comes back from RepoURL unchanged. Every declared
// source (spec.sources) gets the same treatment on its RepoURL and Chart.
func NewGitOpsApplicationEnvelope(fc ObjectFactContext, application GitOpsApplicationObject) (Envelope, error) {
	return fc.objectEnvelope(application.Meta, KubernetesGitOpsApplicationFactKind, func(base objectBase) (map[string]any, error) {
		repoURL := redact.RepoURL(application.RepoURL)
		destinationServer := redact.RepoURL(application.DestinationServer)
		sources := gitOpsSources(application.Sources)
		return sdkfactschema.EncodeKubernetesLiveGitOpsApplication(kuberneteslivev1.GitOpsApplication{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			ControllerKind:       optionalString(application.ControllerKind),
			RepoURL:              optionalString(repoURL),
			Path:                 optionalString(application.Path),
			Chart:                optionalString(redact.RepoURL(application.Chart)),
			TargetRevision:       optionalString(application.TargetRevision),
			Sources:              sources,
			SourceRepoURLs:       gitOpsSourceRepoURLs(repoURL, sources),
			SyncedRevision:       optionalString(application.SyncedRevision),
			SyncStatus:           optionalString(application.SyncStatus),
			HealthStatus:         optionalString(application.HealthStatus),
			DestinationServer:    optionalString(destinationServer),
			DestinationNamespace: optionalString(application.DestinationNamespace),
			DestinationName:      optionalString(application.DestinationName),
			DestinationClusterID: gitOpsDestinationClusterID(application, destinationServer, base.clusterID),
			TrackingID:           optionalString(application.TrackingID),
			Project:              optionalString(application.Project),
			Labels:               sortedStringMap(application.Meta.Labels),
			CorrelationAnchors:   anchors(base.objectID, application.TrackingID),
		})
	})
}

// gitOpsSources redacts every declared source's RepoURL and Chart with
// redact.RepoURL and trims its Path, TargetRevision, and Ref, preserving
// declaration order. A source that is empty in all five fields after that
// treatment (an empty `sources: [{}]` entry, or one whose only content
// failed closed in redaction) is skipped, and the result stays nil when
// nothing remains so `sources` is absent rather than an empty list. A
// credentialed chart or repo URL inside sources never reaches a fact for
// the same reason the scalar fields pass redact.RepoURL (see
// NewGitOpsApplicationEnvelope).
func gitOpsSources(sources []GitOpsSourceObject) []kuberneteslivev1.GitOpsSource {
	var out []kuberneteslivev1.GitOpsSource
	for _, source := range sources {
		mapped := kuberneteslivev1.GitOpsSource{
			RepoURL:        redact.RepoURL(source.RepoURL),
			Path:           strings.TrimSpace(source.Path),
			Chart:          redact.RepoURL(source.Chart),
			TargetRevision: strings.TrimSpace(source.TargetRevision),
			Ref:            strings.TrimSpace(source.Ref),
		}
		if mapped == (kuberneteslivev1.GitOpsSource{}) {
			continue
		}
		out = append(out, mapped)
	}
	return out
}

// gitOpsSourceRepoURLs returns the sorted, deduplicated repository URLs of
// the scalar source and every declared source, all already redacted. It
// inherits nil-when-empty from sortedUniqueStrings, so an application with
// no known repository URL emits no source_repo_urls at all.
func gitOpsSourceRepoURLs(repoURL string, sources []kuberneteslivev1.GitOpsSource) []string {
	urls := make([]string, 0, len(sources)+1)
	urls = append(urls, repoURL)
	for _, source := range sources {
		urls = append(urls, source.RepoURL)
	}
	return sortedUniqueStrings(urls)
}

// gitOpsDestinationClusterID resolves destination_cluster_id. An explicit
// DestinationClusterID on the object always wins. Otherwise the collector's
// own cluster id is emitted only when the destination is provably the
// cluster the collector is reading: the redacted DestinationServer is the
// canonical in-cluster API server URL, or the destination is named
// "in-cluster" (Argo CD's built-in local cluster). Every other destination
// is an external cluster whose operator identity the collector cannot know,
// so the field stays absent instead of guessing.
func gitOpsDestinationClusterID(application GitOpsApplicationObject, destinationServer string, clusterID *string) *string {
	if explicit := optionalString(application.DestinationClusterID); explicit != nil {
		return explicit
	}
	if clusterID == nil {
		return nil
	}
	if isInClusterServer(destinationServer) || strings.EqualFold(strings.TrimSpace(application.DestinationName), "in-cluster") {
		return optionalString(*clusterID)
	}
	return nil
}

// inClusterHosts are the DNS names of the canonical in-cluster Kubernetes
// API server (the `kubernetes` Service in the `default` namespace), with and
// without the cluster-domain suffix.
var inClusterHosts = map[string]struct{}{
	"kubernetes.default.svc":               {},
	"kubernetes.default.svc.cluster.local": {},
}

// isInClusterServer reports whether server (already through redact.RepoURL)
// is exactly the canonical in-cluster API server URL: https scheme, one of
// inClusterHosts, no port or the default :443, and no path beyond "/".
// Scheme and host compare case-insensitively. An opaque form
// (`https:kubernetes.default.svc`, which names no authority at all) and a
// trailing-colon host (`https://kubernetes.default.svc:`) are rejected:
// neither is a URL Argo CD could have synced against as the local cluster,
// so neither may claim the collector's own cluster id.
func isInClusterServer(server string) bool {
	parsed, err := url.Parse(strings.TrimSpace(server))
	if err != nil {
		return false
	}
	if !strings.EqualFold(parsed.Scheme, "https") || parsed.Opaque != "" || parsed.User != nil {
		return false
	}
	if parsed.Host == "" || strings.HasSuffix(parsed.Host, ":") {
		return false
	}
	if _, ok := inClusterHosts[strings.ToLower(parsed.Hostname())]; !ok {
		return false
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return false
	}
	if parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" {
		return false
	}
	return parsed.Path == "" || parsed.Path == "/"
}
