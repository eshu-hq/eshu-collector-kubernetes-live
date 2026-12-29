# Repository Agent Rules

`eshu-collector-kubernetes-live` is a standalone Eshu collector repository
serving live Kubernetes cluster metadata and Kubernetes-relevant secrets/IAM
posture facts over the `collector-sdk/v1alpha1` stdio process protocol (with
the additive `host_scope_cursor` and `telemetry` extensions).

## Hard Boundaries

- **Zero `replace` directives** in `go.mod`. Depend only on published Go proxy
  modules (`github.com/eshu-hq/eshu-sdk/collector`,
  `github.com/eshu-hq/eshu-sdk/factschema`, `github.com/eshu-hq/eshu-sdk/otel`,
  `github.com/eshu-hq/eshu-sdk/runtimecontract`).
- **Import boundary (`boundary_test.go`):** never import Eshu core internals
  (`github.com/eshu-hq/eshu/...`) or another collector module. Kubernetes
  `client-go` and AWS SDK v2 imports stay strictly inside
  `kuberneteslive/clientgo/`.
- **File size and license headers:** every `.go` file must carry the MIT SPDX
  header (`// SPDX-License-Identifier: MIT`) and stay at or below 500 lines.
- **Package documentation:** every non-test Go package directory must have a
  `doc.go` with the MIT SPDX header and a package doc comment.
- **Read-only and metadata-only:** never mutate clusters, never call the
  Kubernetes Secrets API, and never emit Secret values, ConfigMap data values,
  tokens, kubeconfigs, AWS credentials, or assume-role `external_id` values in
  facts, logs, spans, metrics, or errors.

## Telemetry and Wire Contract

- `stdout` carries strictly one JSON `collector.Result` (with optional
  top-level `cursor` and `telemetry` objects); all logs go to `stderr`.
- All metrics use the `eshu_dp_kubernetes_live_` prefix declared in
  `manifest.yaml`, strictly closed-set label allowlists (never cluster IDs,
  namespaces, pod names, resource names, URLs, or secrets), and explicit
  histogram bucket boundaries.
- Enforce `MaxResultBytes` after attaching `Result.Telemetry`; drop
  `Result.Telemetry` with a bounded canonical `stderr` `WARN` if telemetry
  alone would exceed the cap so facts survive within budget.
- Pass `context.WithoutCancel(ctx)` to both `CollectTelemetry` and `Shutdown`
  so canceled claims still drain telemetry deltas and flush spans within the
  bounded shutdown timeout.
- Never echo raw untrusted stdin, OTLP URLs, or credentials in `stderr` errors.

## Verification

- Run `make ci` (`lint`, `test`, and `race` with `COVERAGE_FLOOR` from
  `.github/workflows/ci.yml`) after the final edit.
- Keep `manifest.yaml`, `contract.go`, `grant.example.json`, `README.md`, and
  `docs/reference/telemetry.md` aligned when contracts or module pins change.
- Coverage floor may only rise; never lower `COVERAGE_FLOOR` or skip gates.
