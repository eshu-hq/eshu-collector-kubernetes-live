// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package clientgo is the live cluster backend for the Kubernetes live
// collector: the client-go adapter behind the kuberneteslive.ClientFactory seam.
//
// Provenance: ported from go/internal/collector/kuberneteslive/clientgo/ in
// eshu-hq/eshu (issue eshu-hq/eshu#8859), with the in-tree
// go/internal/collector/kuberneteslive import rewritten to this module's
// kuberneteslive package. Nothing else in the mapping changes, so the redaction
// and parity proofs the emission core carries still describe this adapter.
//
// The adapter is the only place client-go and the Kubernetes typed API are
// imported, so the collector source stays backend-neutral and unit-testable
// with fakes. It authenticates read-only through either the in-cluster
// service account or a kubeconfig file, builds a typed clientset, and
// implements kuberneteslive.Client by listing the fixed core resource set with
// bounded pagination. The #39 families (nodes, PVs, PVCs, ConfigMaps,
// NetworkPolicies, autoscaling/v2 HPAs, policy/v1 PDBs) also degrade a
// NotFound list (an unserved API) to a partial resource_unavailable result.
//
// Optional CRD families (#40: External Secrets, Secrets Store CSI, Gateway
// API, Argo CD, Flux) are probed with one per-group-version discovery lookup
// and listed through a dynamic client (WithDynamicClient; DefaultFactory
// builds it from the same rest.Config). An unserved family is skipped
// silently; External Secrets falls back to v1beta1 only when v1 is not
// served. A forbidden family or a failed group discovery is a scoped gap,
// while a transport error on discovery fails the claim so it retries. Custom
// resources are read field by field through unstructured helpers that treat
// a malformed field as absent; templates, Helm values, provider auth
// parameters, and condition messages are never read. SecretStores and
// ClusterSecretStores are listed only to resolve an ExternalSecret's
// provider, and only the top-level key name under spec.provider is read
// (optional_stores.go).
//
// Platform controller resources (#48: Argo CD AppProjects, Crossplane
// Configurations, ProviderConfigs and XRD-declared Claims and composite
// resources, Karpenter NodePools and EC2NodeClasses, Grafana Operator
// dashboards and folders) use the same probe, gap, and pagination rules
// (optional_platform.go). ProviderConfigs are looked for only in provider
// API groups found through API group discovery, and Claims and composite
// resources only from CompositeResourceDefinitions whose resources pass
// kuberneteslive.ResolvePlatformKind (optional_platform_crossplane.go); a refused
// XRD is a rejected probe and is never listed. Field mappers read a short
// fixed field list and nothing else (optional_platform_map.go).
//
// Amazon EKS targets authenticate without a kubeconfig (eks_auth.go,
// eks_token.go): ambient AWS credentials (IRSA), an optional central
// cross-account sts:AssumeRole verified against the role's account,
// eks:DescribeCluster for the endpoint and CA, and short-lived presigned STS
// bearer tokens installed through rest.Config.WrapTransport and refreshed
// before they expire. An EKS target never falls back to in-cluster or
// kubeconfig credentials; each target builds its own credentials and token
// source, so one failing cluster cannot affect another.
//
// The adapter is read-only and metadata-only by construction: it maps typed
// objects into the collector's neutral metadata views, never calls the Secrets
// API at all, maps only ConfigMap data key names (never values), and never
// reads environment variable values, condition messages, or container
// logs, and it never issues a write, patch, delete, exec, attach,
// portforward, or log request. A forbidden list degrades to a partial result
// with a warning reason rather than aborting the snapshot.
package clientgo
