// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package collector is the Eshu Kubernetes live collector.
//
// It runs through the Eshu component-extension host with the process runner:
// the host passes one bounded collector-sdk/v1alpha1 request on stdin and the
// collector returns one result on stdout. A claim names one Kubernetes
// cluster scope; the collector lists the configured read-only resource set
// through its client seam and emits the kubernetes_live.* facts plus the
// Kubernetes-relevant secrets/IAM posture facts.
//
// The component-extension host forwards the activation config subtree
// verbatim as the SDK request Config, so a request may carry the standard
// host envelope next to the targets: a top-level limits object in snake_case
// or camelCase, mapped onto the claim budgets, and host-minted host_* keys,
// which are accepted and ignored. The exception is host_scope_cursor: it is
// stripped before strict decoding and drives the Class D snapshot-digest
// cursor (cursor.go), which turns a clean snapshot equal to the stored digest
// into an unchanged result, advances committed partial or degraded snapshots
// to the kubernetes-live-unconfirmed sentinel (never holding a stale clean
// digest), omits the cursor on retryable and terminal failures, and emits
// the additive top-level cursor object through HandleWithCursor. Any other
// top-level key fails closed.
//
// Boundary: this package imports only the published SDK modules
// (eshu-sdk/collector, eshu-sdk/factschema, eshu-sdk/otel,
// eshu-sdk/runtimecontract), OpenTelemetry API/SDK packages, the in-repo
// emission core in kuberneteslive/, the standard library, and yaml for the
// manifest metadata and shape tests. It never imports go/internal, another
// collector implementation, or any core Postgres, graph, queue, or lease
// handle; the import-boundary test enforces this. The host, not this package,
// validates the result and owns claims and commits.
//
// Evidence is metadata-only: the collector never emits Secret values,
// ConfigMap data payloads, or environment variable values. Credentials reach
// the process by environment only and never enter facts, source URIs, logs,
// or statuses.
package collector
