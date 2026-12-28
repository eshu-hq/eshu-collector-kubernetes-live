// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"encoding/json"
	"strings"
	"testing"
)

const gitopsCanary = "CANARY_GITOPS_TOKEN"

func gitopsPayload(t *testing.T, application GitOpsApplicationObject) map[string]any {
	t.Helper()
	envelope, err := NewGitOpsApplicationEnvelope(platformFactContext(), application)
	if err != nil {
		t.Fatalf("NewGitOpsApplicationEnvelope() error = %v", err)
	}
	raw, err := json.Marshal(envelope.Payload)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), gitopsCanary) {
		t.Fatalf("payload leaks canary: %s", raw)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func gitopsMeta(name string) ObjectMeta {
	return ObjectMeta{APIGroup: "argoproj.io", Version: "v1alpha1", Resource: "applications", Namespace: "argocd", Name: name, UID: "uid-" + name}
}

func TestGitOpsMultiSourceEmitsSourcesAndRepoURLs(t *testing.T) {
	t.Parallel()

	payload := gitopsPayload(t, GitOpsApplicationObject{
		Meta:           gitopsMeta("multi"),
		ControllerKind: "argocd",
		RepoURL:        "https://bot:" + gitopsCanary + "@charts.example.test?token=" + gitopsCanary,
		Chart:          "web",
		TargetRevision: "1.2.3",
		Sources: []GitOpsSourceObject{
			{RepoURL: "https://bot:" + gitopsCanary + "@charts.example.test?token=" + gitopsCanary, Chart: "oci://bot:" + gitopsCanary + "@ghcr.io/org/charts/web?token=" + gitopsCanary, TargetRevision: " 1.2.3 "},
			{RepoURL: "https://bot:" + gitopsCanary + "@github.com/org/values.git?private_token=" + gitopsCanary, Path: " values/prod ", TargetRevision: "main", Ref: " values "},
			{RepoURL: "https://github.com/org/app.git", Path: "deploy", TargetRevision: "v2"},
			{RepoURL: "https://github.com/org/app.git", Path: "deploy"},
			{},
			{RepoURL: "  ", Path: " ", Chart: " ", TargetRevision: " ", Ref: " "},
		},
		DestinationServer:    "https://kubernetes.default.svc",
		DestinationName:      "in-cluster",
		DestinationNamespace: "shop",
	})
	wantField(t, payload, "repo_url", "https://charts.example.test")
	wantField(t, payload, "chart", "web")
	wantField(t, payload, "sources", []map[string]any{
		{"repo_url": "https://charts.example.test", "chart": "oci://ghcr.io/org/charts/web", "target_revision": "1.2.3"},
		{"repo_url": "https://github.com/org/values.git", "path": "values/prod", "target_revision": "main", "ref": "values"},
		{"repo_url": "https://github.com/org/app.git", "path": "deploy", "target_revision": "v2"},
		{"repo_url": "https://github.com/org/app.git", "path": "deploy"},
	})
	wantField(t, payload, "source_repo_urls", []string{
		"https://charts.example.test", "https://github.com/org/app.git", "https://github.com/org/values.git",
	})
	wantField(t, payload, "destination_name", "in-cluster")
	wantField(t, payload, "destination_cluster_id", "ops-qa-1")
}

func TestGitOpsDestinationClusterIDDerivation(t *testing.T) {
	t.Parallel()

	for _, server := range []string{
		"https://kubernetes.default.svc",
		"https://kubernetes.default.svc:443",
		"https://kubernetes.default.svc/",
		"https://kubernetes.default.svc.cluster.local",
		"https://kubernetes.default.svc.cluster.local:443",
		"https://kubernetes.default.svc.cluster.local/",
		"HTTPS://KUBERNETES.DEFAULT.SVC",
		"HTTPS://Kubernetes.Default.Svc.Cluster.Local:443/",
	} {
		payload := gitopsPayload(t, GitOpsApplicationObject{
			Meta: gitopsMeta("incl"), ControllerKind: "argocd", DestinationServer: server,
		})
		wantField(t, payload, "destination_cluster_id", "ops-qa-1")
	}
	for _, tc := range []struct {
		name   string
		server string
		dest   string
	}{
		{"external", "https://eks-spoke.example.com", "spoke"},
		{"external port", "https://kubernetes.default.svc:8443", ""},
		{"external path", "https://kubernetes.default.svc/apis", ""},
		{"http scheme", "http://kubernetes.default.svc", ""},
		{"opaque", "https:kubernetes.default.svc", ""},
		{"trailing colon", "https://kubernetes.default.svc:", ""},
		{"suffix host", "https://kubernetes.default.svc.example.com", ""},
		{"empty", "", ""},
	} {
		payload := gitopsPayload(t, GitOpsApplicationObject{
			Meta: gitopsMeta("ext"), ControllerKind: "argocd", DestinationServer: tc.server, DestinationName: tc.dest,
		})
		if got, ok := payload["destination_cluster_id"]; ok {
			t.Errorf("%s: destination_cluster_id = %v, want absent", tc.name, got)
		}
	}
	// destination.name alone names the local cluster, case-insensitively.
	payload := gitopsPayload(t, GitOpsApplicationObject{
		Meta: gitopsMeta("named"), ControllerKind: "argocd", DestinationName: " In-Cluster ",
	})
	wantField(t, payload, "destination_name", "In-Cluster")
	wantField(t, payload, "destination_cluster_id", "ops-qa-1")
	// An explicit destination cluster id always wins, even for an external server.
	payload = gitopsPayload(t, GitOpsApplicationObject{
		Meta: gitopsMeta("explicit"), ControllerKind: "argocd",
		DestinationServer: "https://eks-spoke.example.com", DestinationClusterID: " spoke-1 ",
	})
	wantField(t, payload, "destination_cluster_id", "spoke-1")
}

func TestGitOpsLegacySingleSourceStillWorks(t *testing.T) {
	t.Parallel()

	payload := gitopsPayload(t, GitOpsApplicationObject{
		Meta: gitopsMeta("legacy"), ControllerKind: "argocd",
		RepoURL: "https://bot:" + gitopsCanary + "@github.com/org/repo.git?token=" + gitopsCanary,
		Path:    "deploy", DestinationServer: "https://eks-spoke.example.com", DestinationName: "spoke",
	})
	wantField(t, payload, "repo_url", "https://github.com/org/repo.git")
	wantField(t, payload, "source_repo_urls", []string{"https://github.com/org/repo.git"})
	wantField(t, payload, "destination_name", "spoke")
	if _, ok := payload["sources"]; ok {
		t.Errorf("sources = %v, want absent for a legacy single-source app", payload["sources"])
	}
	if _, ok := payload["destination_cluster_id"]; ok {
		t.Errorf("destination_cluster_id = %v, want absent for an external cluster", payload["destination_cluster_id"])
	}
	// No repo URL anywhere: both repo-url fields stay absent, never empty lists.
	payload = gitopsPayload(t, GitOpsApplicationObject{Meta: gitopsMeta("bare"), ControllerKind: "flux", Path: "./apps"})
	if _, ok := payload["source_repo_urls"]; ok {
		t.Errorf("source_repo_urls = %v, want absent when no repo URL is known", payload["source_repo_urls"])
	}
	if _, ok := payload["sources"]; ok {
		t.Errorf("sources = %v, want absent", payload["sources"])
	}
}
