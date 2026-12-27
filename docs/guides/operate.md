# Operate

## How it gets run

The host runs one claim per process invocation. With no arguments
(or `--sdk-stdio`) the binary reads one `collector-sdk/v1alpha1`
request from stdin and writes one result to stdout. The host
validates the result and owns claims and commits.

Installing it first? See [Seed and install](seed-and-install.md).

## What to watch

Diagnostics go to stderr through the handler log. That's your
first stop when a claim misbehaves. The manifest declares metric
prefix `eshu_dp_kubernetes_live_collector_` as declared only: the
collector emits no metric under this prefix, so don't build
dashboards expecting it yet.

## Host scope cursor

The host may inject `config.host_scope_cursor` (eshu-hq/eshu#13386). The
collector strips it before strict config parsing; a malformed or oversized
value fails open to a full scan with one `ignored_invalid` diagnostic, never
a terminal failure. Every claim still lists the whole cluster: the cursor
only decides whether a clean snapshot is re-emitted.

| Situation | Result | `cursor` object |
|---|---|---|
| No stored cursor, stored unconfirmed sentinel, or any guard mismatch | `complete` with all facts | advance to the new digest, `full_at` set to now |
| Clean snapshot, digest equals the stored `cursor_value`, guards match, `full_at` under 24 h | `unchanged`, zero facts | same digest, metadata kept (`full_at` unchanged) |
| Stored `full_at` 24 h old or older, or missing | `complete` with all facts | advance, `full_at` refreshed (backstop) |
| `partial`, or degraded `complete` (any warning fact, partial/warning/failure status, or hint without `complete:` prefix) | all facts (own `freshness_hint`, never copying a stale clean hint) | `{"cursor_value": "kubernetes-live-unconfirmed"}` (`hold` omitted/`false`; `etag`, `serial`, `watermark_at`, `metadata` omitted) |
| `retryable` or `terminal` (including budget failures) | failure result | none, ever |

`cursor_value` is the snapshot's existing canonical `complete:<sha256>`
FreshnessHint (sorted fact keys and payloads; timestamps and run-scoped IDs
excluded). The guards in `cursor.metadata` are `config_fingerprint` (a
SHA-256 of the effective non-secret target settings: collector instance,
scope, cluster identity labels, sanitized `source_uri`, AWS region, role
ARN, EKS cluster name, disabled platform families, and emission budgets;
kubeconfig tokens, CAs, service-account tokens, AWS credentials, and the
assume-role external ID are never inputs), `digest_version`
(`k8s-live-cursor-v1`), and `full_at`. No URL, token, or secret appears in
any cursor field.

Both `partial` and degraded `complete` commits overwrite the scope's active
generation in core Eshu, so the collector advances the cursor to the
unconfirmed sentinel `kubernetes-live-unconfirmed` instead of emitting
`{"hold": true}`. Holding a prior clean digest would allow a subsequent
recovery to that same cluster state to match the stale cursor and return
`unchanged`, stranding the graph on the degraded generation until the 24 h
backstop. Because `kubernetes-live-unconfirmed` lacks the `complete:` prefix
and carries no guard metadata, it can never match a subsequent claim as
`unchanged` (even if the next claim is also degraded).

Every committed `complete`, `partial`, or `unchanged` claim logs one closed
`scope_cursor` decision line on stderr (`miss`, `advanced`, `unchanged`, or
`backstop_forced`, with closed `reason` tokens such as `guard_mismatch` or
`unconfirmed`). `retryable` and `terminal` failure results (including budget
failures) never emit a `"cursor"` object and never log a cursor decision
line; the only `scope_cursor` stderr line possible before a failure is
`ignored_invalid` if the injected `host_scope_cursor` itself was malformed
or oversized.

A cluster that always carries a warning fact (for example a permanently
ambiguous ingress backend) always emits the `kubernetes-live-unconfirmed`
sentinel, so it re-emits every claim. That is deliberate: a snapshot with
warnings is not full evidence. Watch-based incremental collection is a
separate, later step.

## Dependencies

| Dependency | Version or contract | Where it's pinned |
|---|---|---|
| `github.com/eshu-hq/eshu-sdk/collector` | exact pin in `go.mod` | [go.mod](../../go.mod) |
| `github.com/eshu-hq/eshu-sdk/factschema` | exact pin in `go.mod` | [go.mod](../../go.mod) |
| Host protocol | `collector-sdk/v1alpha1`, `process` adapter | [manifest.yaml](../../manifest.yaml) |
| Eshu core compatibility | `>=0.1.1 <0.2.0` | [manifest.yaml](../../manifest.yaml) |
| Producer identity | `dev.eshu.collector.kubernetes-live`, version `0.3.0` | [manifest.yaml](../../manifest.yaml) |

No `replace` directives, no core imports. Producer grants are
issued by Eshu core, not this repo.
[grant.example.json](../../grant.example.json) is the request shape:
one grant per declared kind for this producer and version.
