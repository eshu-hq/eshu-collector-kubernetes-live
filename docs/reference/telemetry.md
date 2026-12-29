# Telemetry Reference

`eshu-collector-kubernetes-live` emits bounded OpenTelemetry metrics, live
distributed trace spans, and canonical structured JSON logs using
`github.com/eshu-hq/eshu-sdk/otel` (`BootstrapCollector`) and
`github.com/eshu-hq/eshu-sdk/runtimecontract/telemetrycontract`.

## Bootstrap and lifecycle

Each `--sdk-stdio` claim invocation calls `eshuotel.BootstrapCollector` with:

| Setting | Value |
|---|---|
| `service.name` | `eshu-collector-kubernetes-live` |
| `service.namespace` | `eshu` (`telemetrycontract.DefaultServiceNamespace`) |
| `service.version` | `metadata.version` from embedded `manifest.yaml` |
| `component` | `kubernetes_live` |
| `runtime_role` | `collector` |
| Log destination | `stderr` (never `stdout`, which carries the JSON wire result) |
| Shutdown timeout | `500ms` (`DefaultCollectorShutdownTimeout`, non-fatal) |

Both `rt.CollectTelemetry` and `rt.Shutdown` run with
`context.WithoutCancel(ctx)` so a canceled claim still snapshots in-process
metric deltas and flushes spans within the bounded timeout. Before bootstrap,
the collector installs a no-op `otel.SetErrorHandler` and
`otel.SetLogger(logr.Discard())` so OTLP exporter failures never emit
plain-text diagnostics to `stderr` and corrupt canonical JSON logs. Any
collection or shutdown error is logged as a bounded `WARN` on `stderr` without
failing the claim or echoing raw endpoint URLs or credentials.

## W3C Trace Context propagation

Trace context joins the host span in two ways:

1. **Request envelope (primary):** optional top-level `trace_context` object on
   the stdin request (`traceparent`, optional `tracestate`), validated before
   extraction.
2. **Environment fallback:** `TRACEPARENT` and `TRACESTATE` environment
   variables when `request.trace_context` is absent or empty.

When a valid parent span context is present, all collector spans join that
trace and canonical `stderr` JSON log records carry matching top-level
`trace_id`, `span_id`, and `severity_number` fields.

## Spans

| Span name | Scope | Attributes (strictly closed-set allowlisted) | Error handling |
|---|---|---|---|
| `kubernetes_live.snapshot` | One cluster snapshot in `kuberneteslive.Source` | `error.class` (on error: `canceled`, `deadline_exceeded`, `collection_failed`) | Sets bounded `error.class` and `codes.Error` (never records raw errors) |
| `kubernetes_live.api_call` | Each Kubernetes API call (`ping`, `list_*`) | `operation` (closed-set allowlisted), `error.class` (on error: `canceled`, `deadline_exceeded`, `api_error`) | Sets bounded `error.class` and `codes.Error` (never records raw errors) |
| `kubernetes_live.eks.auth` | Amazon EKS STS/DescribeCluster resolution in `kuberneteslive/clientgo` | `eks.auth.assume_role` (`bool`), `eks.auth.stage` (on error, closed-set), `error.class` (on error, closed-set) | Sets bounded `eks.auth.stage`, `error.class`, and `codes.Error` (never records raw errors) |

Spans never carry cluster IDs, cluster names, AWS regions, role ARNs, raw
error messages, or exception events. Spans export over OTLP only when
`OTEL_EXPORTER_OTLP_ENDPOINT` is set; when unset, no OTLP exporter is
initialized.

## Metrics (`Result.Telemetry`)

In-process OTEL metrics are recorded into `sdkmetric.ManualReader` and
serialized into `collector.Result.Telemetry` for host-side cumulative replay.
Every metric shares the manifest prefix `eshu_dp_kubernetes_live_`.

| Metric name | Type | Unit | Labels (strictly closed-set allowlisted) |
|---|---|---|---|
| `eshu_dp_kubernetes_live_claims_total` | Counter | `{claim}` | `mode`, `outcome`, `failure_class` |
| `eshu_dp_kubernetes_live_facts_emitted_total` | Counter | `{fact}` | `fact_kind` |
| `eshu_dp_kubernetes_live_warnings_total` | Counter | `{warning}` | `warning_kind`, `reason` |
| `eshu_dp_kubernetes_live_api_calls_total` | Counter | `{call}` | `operation`, `outcome` |
| `eshu_dp_kubernetes_live_snapshot_duration_seconds` | Histogram | `s` | `mode`, `outcome` |

### Explicit histogram buckets

`eshu_dp_kubernetes_live_snapshot_duration_seconds` declares explicit bucket
boundaries (seconds):

```text
0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300
```

### Closed-set label allowlists

Every metric label passes through an explicit closed-set allowlist before
recording. Cluster IDs, cluster names, namespaces, pod names, resource names,
URLs, and credentials never enter any metric label.

| Label | Allowed values |
|---|---|
| `mode` | `live`, `replay`, `unknown` |
| `outcome` (claim/duration) | `complete`, `partial`, `unchanged`, `retryable`, `terminal`, `canceled`, `other` |
| `failure_class` | `none`, `invalid_config`, `claim_deadline_exceeded`, `record_budget_exceeded`, `payload_budget_exceeded`, `result_budget_exceeded`, `collection_failed`, `canceled`, `other` |
| `fact_kind` | The 27 fact kinds declared in `manifest.yaml`, else `other` |
| `warning_kind` | `kubernetes_live.warning`, `secrets_iam_coverage_warning`, `other` |
| `reason` | `forbidden_resource`, `resource_unavailable`, `discovery_failed`, `partial_list`, `invalid_owner_reference`, `selector_ambiguous`, `other` |
| `operation` | `ping`, `list_namespaces`, `list_services`, `list_serviceaccounts`, `list_roles`, `list_clusterroles`, `list_rolebindings`, `list_clusterrolebindings`, `list_deployments`, `list_replicasets`, `list_statefulsets`, `list_daemonsets`, `list_cronjobs`, `list_jobs`, `list_pods`, `list_ingresses`, `list_nodes`, `list_persistentvolumes`, `list_persistentvolumeclaims`, `list_configmaps`, `list_networkpolicies`, `list_horizontalpodautoscalers`, `list_poddisruptionbudgets`, `list_optional_resources`, `other` |
| `outcome` (API call) | `ok`, `error` |

### `MaxResultBytes` budget protection

`MaxResultBytes` is enforced both before and after attaching `Result.Telemetry`.
If collected facts fit within `MaxResultBytes` on their own, but attaching
`Result.Telemetry` pushes the encoded wire JSON over `MaxResultBytes`, the
collector drops `Result.Telemetry` and logs a bounded canonical `WARN` record
on `stderr` (`dropping result telemetry to stay within max_result_bytes budget`)
so collected facts survive within budget.

## Canonical `stderr` JSON logging

`rt.Logger` (`telemetrycontract.NewLoggerWithWriter` pointed at `stderr`) is
wired into both `kuberneteslive.Source.Logger` and `clientgo.WithLogger`:

- `stdout` carries strictly one JSON `collector.Result` document (plus optional
  top-level `cursor` and `telemetry` fields) and nothing else.
- `stderr` receives structured JSON lines: canonical source snapshot completion,
  optional CRD probes, ExternalSecret provider resolution summaries, Crossplane
  managed-resource fetch counts, EKS auth failure diagnostics, telemetry
  warnings, plus bounded claim and `scope_cursor` decision records.

## Environment variables

| Variable | Default | Purpose |
|---|---|---|
| `OTEL_EXPORTER_OTLP_ENDPOINT` | Unset (disabled) | OTLP collector endpoint (`host:port` or `http(s)://...`) for trace export |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `grpc` | OTLP transport: `grpc` or `http/protobuf` |
| `OTEL_EXPORTER_OTLP_INSECURE` | `false` | Set `true` to disable TLS for bare `host:port` OTLP endpoints |
| `TRACEPARENT` | Unset | W3C traceparent fallback when `request.trace_context` is absent |
| `TRACESTATE` | Unset | Optional W3C tracestate fallback paired with `TRACEPARENT` |

## Redaction guarantees

- Kubeconfig files, bearer tokens, in-cluster service-account tokens, AWS
  credentials, presigned STS tokens, and EKS assume-role `external_id` values
  never appear in metrics, spans, logs, facts, or `stdout`.
- Secret and ConfigMap values are never collected or logged.
- Malformed stdin requests and invalid OTLP configuration fail closed without
  echoing raw untrusted input, URLs, or credentials to `stderr`.
