// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command collector is the Eshu Kubernetes live collector entrypoint.
//
// With no arguments (or --sdk-stdio) it serves one claim: it reads one
// collector-sdk/v1alpha1 request from stdin, bootstraps OpenTelemetry via
// eshu-sdk/otel BootstrapCollector (joining host W3C traceparent from
// request.trace_context or TRACEPARENT/TRACESTATE, recording bounded
// eshu_dp_kubernetes_live_* metrics for Result.Telemetry, exporting optional
// OTLP spans with a bounded non-fatal shutdown, and routing canonical JSON
// logs to stderr), runs the live Kubernetes client-go backend (or replays a
// configured cassette), logs bounded JSON lines to stderr (the claim line,
// canonical source and EKS auth records, one scope_cursor decision line on
// committed complete, partial, or unchanged results, and an ignored_invalid
// line when a malformed host_scope_cursor was injected; retryable and
// terminal failures log no cursor decision line), and writes one pure JSON
// SDK result to stdout with optional telemetry and top-level cursor objects
// (cursor omitted on retryable and terminal failures, and set to the
// kubernetes-live-unconfirmed sentinel on committed partial or degraded
// snapshots).
//
// With the seed subcommand it writes its own binary and embedded manifest into
// a target directory so an init container can install the component without a
// shell.
package main
