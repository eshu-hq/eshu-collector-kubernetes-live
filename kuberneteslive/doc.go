// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package kuberneteslive is the extracted Kubernetes live collector emission core
// (eshu-hq/eshu#8859, destination repository eshu-collector-kubernetes-live).
//
// It emits the same kubernetes_live.* and secrets-IAM posture facts as the
// in-tree source it was extracted from, built only on the published SDK
// contracts github.com/eshu-hq/eshu-sdk/collector and
// github.com/eshu-hq/eshu-sdk/factschema, at the versions go.mod pins.
//
// There are no replace directives and no imports of the core repository.
// Ported files carry a provenance note naming the in-tree origin file and the
// core commit they were cut from; behavior parity with that commit is pinned
// by the parity proof test in this package.
//
// Beyond the in-tree port (eshu-hq/eshu-collector-kubernetes-live#39) the
// collector emits ten metadata-only object kinds — service, ingress, node,
// persistent_volume_claim, persistent_volume, config_map_metadata,
// secret_metadata, network_policy, hpa, pdb — and kubernetes_live.pod_template
// at schema 1.4.0 (node, Secret/ConfigMap/PVC reference names, resource
// quantities, security posture, restart counts, conditions). ConfigMap facts
// carry key names only. Secret facts are never read from the API: a
// SecretMetadataProvider (default InferredSecretMetadataProvider) derives them
// from the Secret names the snapshot already observed, keyed on
// SecretObjectID; a provider that reports one Secret twice is merged into a
// single fact. A forbidden or unserved family degrades to a scoped warning and
// a partial generation.
//
// Optional CRDs (eshu-hq/eshu-collector-kubernetes-live#40) add three kinds:
// external_secret (ExternalSecret and SecretProviderClass bindings: store,
// remote key references, target Secret names), gateway_route (Gateway API
// routes with their resolved parent Gateways), and gitops_application (Argo
// CD and Flux applications). Client.ListOptionalResources reports only the
// families the cluster serves; an absent family emits nothing, and a
// forbidden or undiscoverable one becomes a scoped warning and a partial
// generation (OptionalResources.Gaps). An ExternalSecret's provider is
// resolved (#45) from the single top-level spec.provider key of the
// SecretStore or ClusterSecretStore it names; nothing under that key is read,
// and an unknown, ambiguous, or mixed store leaves the provider empty so
// downstream bridges fail closed. OptionalResources.ProviderResolutions
// counts the outcomes for one structured log line. Every target Secret name
// joins the secret-metadata pass as an inferred reference. Repository and
// destination URLs, and every Flux chart reference, pass redact.RepoURL,
// which drops userinfo, the query string, the fragment, and path matrix
// parameters, and fails closed on any "@" (or `%40`) outside the userinfo,
// checked before those parts are cut. One structured log line per family
// records its discovery outcome.
//
// Platform controller resources (eshu-hq/eshu-collector-kubernetes-live#48,
// platform_resources.go) add one more kind, platform_resource, for Argo CD
// AppProjects, Crossplane Configurations, ProviderConfigs and dynamic
// Claims/XRs, Karpenter NodePools and EC2NodeClasses, and Grafana Operator
// dashboards and folders. Each fact carries identity, labels, condition type,
// status and reason, and a small typed summary; no spec blob, Secret value,
// condition message, dashboard JSON, free-text description, or URL credential
// is ever part of it. A ProviderConfig contributes only the NAME of its
// credentials Secret. ResolvePlatformKind (platform_rules.go) mirrors the
// reducer's acceptance rules, and both the adapter and the envelope builder
// apply it, so a hostile XRD naming secrets or a built-in group never reaches
// a list call or a fact. Each family is on by default and the operator can
// switch one off per target (ClusterTarget.DisabledPlatformFamilies, set from
// the platform_resources config block).
//
// Service and Ingress annotations pass only an exact-key allowlist
// (FilterServiceAnnotations, FilterIngressAnnotations), never a prefix, so
// credential-bearing controller annotations such as
// alb.ingress.kubernetes.io/auth-idp-oidc never reach a fact. Every emitted
// label, selector, and annotation map drops keys the SDK classifies as
// sensitive-shaped (for example secrets-store.csi.k8s.io/used) and the SDK
// safe names whose carve-out is value-bound (env_from_secret,
// bearer_token_authentication_enabled, http_tokens, imds_http_tokens), in any
// case, instead of letting the result validator reject the snapshot on an
// arbitrary label string under one of them; selector matching reads
// the raw maps first, so relationships are unaffected.
package kuberneteslive
