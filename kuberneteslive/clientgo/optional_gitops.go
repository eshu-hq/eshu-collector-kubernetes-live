// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// GitOps controller applications: Argo CD Applications and ApplicationSets,
// Flux Kustomizations and HelmReleases. Only source coordinates, revisions,
// sync and health status, and destination are read; Helm values,
// valuesObject, parameters, plugin env, kubeConfig secret refs, and condition
// messages are never read. URLs are passed raw to the collector, which
// sanitizes them with redact.RepoURL at emission.

// Controller kinds for GitOpsApplicationObject.ControllerKind.
const (
	controllerArgoCD = "argocd"
	controllerFlux   = "flux"
)

func (r *optionalRun) collectGitOpsApplications(ctx context.Context) error {
	for _, family := range []struct {
		family optionalFamily
		mapper func(kuberneteslive.ObjectMeta, map[string]any) kuberneteslive.GitOpsApplicationObject
	}{
		{familyArgoApplications, argoApplicationObject},
		{familyArgoApplicationSets, argoApplicationSetObject},
		{familyFluxKustomizations, fluxKustomizationObject},
		{familyFluxHelmReleases, fluxHelmReleaseObject},
	} {
		err := r.list(ctx, family.family, func(version string, item *unstructured.Unstructured) {
			meta := unstructuredMeta(family.family.group, version, family.family.resource, item)
			r.out.GitOpsApplications = append(r.out.GitOpsApplications, family.mapper(meta, item.Object))
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// argoSource picks the Application spec's source: a non-empty spec.source
// (an empty `source: {}` must not mask spec.sources), else the
// first spec.sources entry that names a path or chart (a multi-source app's
// "ref" values source names neither), else the first entry. It returns the
// source and its index in spec.sources (-1 for spec.source).
func argoSource(spec map[string]any) (map[string]any, int) {
	if source := nestedMap(spec, "source"); len(source) > 0 {
		return source, -1
	}
	sources := nestedMaps(spec, "sources")
	for i, source := range sources {
		if nestedString(source, "path") != "" || nestedString(source, "chart") != "" {
			return source, i
		}
	}
	if len(sources) > 0 {
		return sources[0], 0
	}
	return nil, -1
}

// argoSpecObject maps the source, destination, and project of an Argo CD
// Application spec (or ApplicationSet template spec).
func argoSpecObject(meta kuberneteslive.ObjectMeta, spec map[string]any) (kuberneteslive.GitOpsApplicationObject, int) {
	source, index := argoSource(spec)
	return kuberneteslive.GitOpsApplicationObject{
		Meta:                 meta,
		ControllerKind:       controllerArgoCD,
		RepoURL:              nestedString(source, "repoURL"),
		Path:                 nestedString(source, "path"),
		Chart:                nestedString(source, "chart"),
		TargetRevision:       nestedString(source, "targetRevision"),
		DestinationServer:    nestedString(spec, "destination", "server"),
		DestinationNamespace: nestedString(spec, "destination", "namespace"),
		Project:              nestedString(spec, "project"),
	}, index
}

// argoApplicationObject maps one Argo CD Application with its observed sync
// revision, sync status, and health status.
func argoApplicationObject(meta kuberneteslive.ObjectMeta, obj map[string]any) kuberneteslive.GitOpsApplicationObject {
	application, index := argoSpecObject(meta, nestedMap(obj, "spec"))
	application.SyncedRevision = nestedString(obj, "status", "sync", "revision")
	if revisions := nestedStrings(obj, "status", "sync", "revisions"); application.SyncedRevision == "" && index >= 0 && index < len(revisions) {
		application.SyncedRevision = revisions[index]
	}
	application.SyncStatus = nestedString(obj, "status", "sync", "status")
	application.HealthStatus = nestedString(obj, "status", "health", "status")
	return application
}

// argoApplicationSetObject maps one ApplicationSet from its template spec.
// Template fields may hold generator placeholders such as {{path}}; they are
// emitted as declared. An ApplicationSet has no sync or health status.
func argoApplicationSetObject(meta kuberneteslive.ObjectMeta, obj map[string]any) kuberneteslive.GitOpsApplicationObject {
	application, _ := argoSpecObject(meta, nestedMap(obj, "spec", "template", "spec"))
	return application
}

// fluxKustomizationObject maps one Flux Kustomization. Its repository URL
// and declared revision live on the referenced source object, which the
// collector does not list, so they stay absent.
func fluxKustomizationObject(meta kuberneteslive.ObjectMeta, obj map[string]any) kuberneteslive.GitOpsApplicationObject {
	return kuberneteslive.GitOpsApplicationObject{
		Meta:                 meta,
		ControllerKind:       controllerFlux,
		Path:                 nestedString(obj, "spec", "path"),
		SyncedRevision:       nestedString(obj, "status", "lastAppliedRevision"),
		SyncStatus:           conditionReason(obj, "Ready"),
		HealthStatus:         conditionReason(obj, "Healthy"),
		DestinationNamespace: nestedString(obj, "spec", "targetNamespace"),
	}
}

// fluxHelmReleaseObject maps one Flux HelmRelease: chart name and declared
// version, and the last attempted revision.
func fluxHelmReleaseObject(meta kuberneteslive.ObjectMeta, obj map[string]any) kuberneteslive.GitOpsApplicationObject {
	return kuberneteslive.GitOpsApplicationObject{
		Meta:                 meta,
		ControllerKind:       controllerFlux,
		Chart:                nestedString(obj, "spec", "chart", "spec", "chart"),
		TargetRevision:       nestedString(obj, "spec", "chart", "spec", "version"),
		SyncedRevision:       nestedString(obj, "status", "lastAttemptedRevision"),
		SyncStatus:           conditionReason(obj, "Ready"),
		HealthStatus:         conditionReason(obj, "Released"),
		DestinationNamespace: nestedString(obj, "spec", "targetNamespace"),
	}
}
