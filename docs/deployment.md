# Deployment, Configuration, and Operations

This guide covers running, configuring, installing, operating, troubleshooting,
and releasing `eshu-collector-kubernetes-live`. Start from
[config.example.yaml](../config.example.yaml) for both live and cassette forms.

## Quickstart

No cluster or credentials are required to replay the checked-in cassette from
the repository root:

```bash
go build -o /tmp/collector ./cmd/collector
/tmp/collector --sdk-stdio < examples/quickstart-request.json \
  | jq '{state, facts: [.facts[].kind]}'
```

To target a live cluster, replace `config` in the request with:

```json
{ "cluster_id": "my-cluster", "source_uri": "https://kubernetes.default.svc" }
```

Provide credentials via `KUBECONFIG` or an in-cluster service account, and
bind the read-only `ClusterRole` in
[Read-only Kubernetes RBAC](reference/kubernetes-readonly-rbac.md). With neither
credential source, the claim fails closed with a retryable error.

## Seed and install

```bash
collector seed --dest DIR --image-ref ghcr.io/eshu-hq/eshu-collector-kubernetes-live@sha256:<digest>
```

`seed` writes `DIR/collector` (mode `0755`) and `DIR/manifest.yaml`
(embedded). Without `--image-ref`, `COLLECTOR_IMAGE_REF` supplies the
reference. Keep image references digest-pinned (`@sha256:...`).

## Configuration

Host-minted `host_*` keys are accepted and ignored, except `host_scope_cursor`
(see [Host scope cursor](#host-scope-cursor)). Any other unknown top-level key
fails closed without naming the key.

| Name | Required | Default | What it does |
|---|---|---|---|
| `host.sourceSystem` | Yes (example) | `kubernetes_live` | Source system recorded on facts |
| `host.scope.kind` | Yes (example) | `cluster` | Host scope kind derived from `cluster_id` |
| `process.stdout_limit_bytes` | No | `4194304` (example `67108864`) | Host cap on result size; raise with `max_result_bytes` |
| `config.cluster_id` | Yes per target | None | Durable cluster identity; part of every fact key |
| `config.source_uri` | Yes per target | None | Credential-free source address recorded on facts |
| `config.display_name` | No | Empty | Operator-facing cluster label |
| `config.provider` | No | Empty | Provider label (`eks`, `gke`, `aks`, `kind`) |
| `config.environment` | No | Empty | Operator-declared environment label |
| `config.gcp_workload_pool` | No | Empty | GKE Workload Identity pool; enables GCP binding facts |
| `config.fencing_token` | No | Claim token wins | Ordering token so stale runs cannot overwrite newer facts |
| `config.aws.region` | With `config.eks` | None | AWS region for `eks:DescribeCluster` and STS presigning |
| `config.aws.assume_role.mode` | With `assume_role` | None | Only `central_assume_role` is supported (static keys rejected) |
| `config.aws.assume_role.role_arn` | With `assume_role` | None | IAM role ARN assumed before describing the cluster |
| `config.aws.assume_role.external_id` | With `assume_role` | None | External ID for `sts:AssumeRole` (never logged or emitted) |
| `config.eks.cluster_name` | With `config.aws` | None | EKS cluster name |
| `config.platform_resources.<family>` | No | `true` | Toggle `argocd`, `crossplane`, `karpenter`, or `grafana` |
| `config.platform_resources.crossplane_managed_resources` | No | Empty | `<group>/<resource>` allowlist for bounded managed-resource `GET`s from Composite `resourceRefs` (empty makes no calls) |
| `config.cassette_file` | Alternative | None | Recorded snapshot to replay (cannot mix with live targets) |
| `config.limits.max_records_per_claim` | No | `50000` | Max facts per claim (ceiling `1000000`) |
| `config.limits.max_payload_bytes` | No | `1048576` | Max bytes per fact payload (ceiling `16 MiB`) |
| `config.limits.max_result_bytes` | No | `3145728` | Max bytes written to stdout (ceiling `256 MiB`) |
| `config.limits.claim_timeout_seconds` | No | `300` | Max wall-clock seconds per claim (ceiling `3600`) |

Limits accept `snake_case` or `camelCase`; target values win over top-level
`limits`, then defaults.

### Credentials and least privilege

- Targets without `aws`/`eks` use `KUBECONFIG` (wins) or the in-cluster
  service account token. Neither present fails closed (retryable).
- Targets with `aws` and `eks` use ambient AWS credentials (e.g., IRSA),
  optional `central_assume_role`, `eks:DescribeCluster`, and short-lived
  `k8s-aws-v1` STS bearer tokens. They never fall back to `KUBECONFIG` or
  in-cluster credentials.
- The live backend issues `list` calls only (no `watch` or writes), plus one
  bounded `get` per Composite-referenced Crossplane managed resource the
  operator allowlisted in `crossplane_managed_resources` (empty by default),
  and
  never calls the Secrets API. `ConfigMaps` return data on `list`, so only key
  names are kept and values are discarded.
- Optional CRDs not served by the cluster are skipped silently; forbidden
  families emit a scoped `forbidden_resource` warning and a partial generation.
  See [Read-only Kubernetes RBAC](reference/kubernetes-readonly-rbac.md).

## Claim budget and trust boundary

- **No direct persistence:** Never writes to Eshu's graph, Postgres, or queues.
- **Deadline and budget:** Stops starting work before the deadline and returns
  retryable `claim_deadline_exceeded`. Oversized results fail terminal with
  `result_budget_exceeded`. Neither emits a `cursor` object.
- **Telemetry:** Metrics under `eshu_dp_kubernetes_live_` (declared in
  [manifest.yaml](../manifest.yaml)) are recorded in-process via
  `eshu-sdk/otel` and relayed in `Result.Telemetry`; live spans and canonical
  JSON logs on `stderr` are documented in
  [Telemetry reference](reference/telemetry.md).

## Host scope cursor

The host may inject `config.host_scope_cursor` (aligned with
`collector-sdk/v1alpha3` cursor semantics). The collector strips it before
strict config parsing; a malformed or oversized value fails open to a full scan
with one `ignored_invalid` diagnostic, never a terminal failure. Every claim
still lists the whole cluster; the cursor controls whether a clean snapshot is
re-emitted.

| Situation | Result | `cursor` object |
|---|---|---|
| No stored cursor, unconfirmed sentinel, or guard mismatch | `complete` with all facts | Advance to new digest, `full_at` set to now |
| Clean snapshot, digest matches `cursor_value`, guards match, `full_at` < 24 h | `unchanged`, zero facts | Keep digest and `full_at` |
| Stored `full_at` >= 24 h or missing | `complete` with all facts | Advance, `full_at` refreshed (backstop) |
| `partial`, or degraded `complete` (any warning fact/status or non-`complete:` hint) | All facts | `{"cursor_value": "kubernetes-live-unconfirmed"}` (no metadata) |
| `retryable` or `terminal` failure | Failure result | None |

Clean cursors use `complete:<sha256>` with metadata `config_fingerprint`
(SHA-256 of non-secret target config), `digest_version` (`k8s-live-cursor-v1`),
and `full_at`. No URL, token, or secret appears in any cursor field. Each
committed claim logs one `scope_cursor` decision line on stderr (`miss`,
`advanced`, `unchanged`, or `backstop_forced`).

## Facts emitted

Mirrors `spec.emittedFacts` in [manifest.yaml](../manifest.yaml) (27 kinds,
`reported` confidence; `kubernetes_live.pod_template` is `1.4.0`, the other
26 are `1.0.0`):

| Fact kind | What you get |
|---|---|
| `kubernetes_live.pod_template` | Pod shape, node, Secret/ConfigMap/PVC ref names, requests/limits, security posture |
| `kubernetes_live.relationship` | One link between two Kubernetes objects |
| `kubernetes_live.warning` | Part of the cluster could not be read fully |
| `kubernetes_live.namespace` | One namespace |
| `kubernetes_live.service` | Service type, ports, selector, load balancer |
| `kubernetes_live.ingress` | Ingress class, hosts, paths, TLS Secret names |
| `kubernetes_live.node` | Node provider ID, instance type, zone, readiness |
| `kubernetes_live.persistent_volume_claim` | PVC class, size, phase |
| `kubernetes_live.persistent_volume` | PV class, size, claim, CSI handle |
| `kubernetes_live.config_map_metadata` | ConfigMap key names (never values) |
| `kubernetes_live.secret_metadata` | Inferred Secret reference names (never read) |
| `kubernetes_live.network_policy` | NetworkPolicy selector, types, rule counts |
| `kubernetes_live.hpa` | HPA target and replica bounds |
| `kubernetes_live.pdb` | PDB selector and health counts |
| `kubernetes_live.external_secret` | ExternalSecret or SecretProviderClass bindings (no values) |
| `kubernetes_live.gateway_route` | Gateway API HTTPRoute or GRPCRoute |
| `kubernetes_live.gitops_application` | Argo CD Application/ApplicationSet or Flux Kustomization/HelmRelease |
| `kubernetes_live.platform_resource` | Argo CD AppProject, Crossplane Config/ProviderConfig/Claim/XR, Karpenter NodePool/EC2NodeClass, or Grafana dashboard/folder |
| `k8s_service_account` | Service account metadata |
| `k8s_rbac_role` | RBAC role rules |
| `k8s_rbac_binding` | RBAC binding subjects and role ref |
| `k8s_workload_identity_use` | Workload using a cloud identity |
| `k8s_gcp_workload_identity_binding` | Service account bound to a GCP identity |
| `k8s_service_account_token_posture` | Service account token mount posture |
| `eks_irsa_annotation` | EKS IRSA annotation link |
| `eks_pod_identity_association` | EKS Pod Identity link |
| `secrets_iam_coverage_warning` | Partial secrets/IAM coverage warning |

## Troubleshooting

- **Missing credentials:** Set `KUBECONFIG` or run in-cluster; EKS targets need
  both `aws` and `eks` config blocks plus ambient AWS credentials.
- **`forbidden_resource` warning:** Grant `list` for the named resource group
  in the `ClusterRole` (never grant `secrets`).
- **`claim_deadline_exceeded` / `result_budget_exceeded`:** Narrow scope,
  disable unneeded `platform_resources` families, or raise `max_result_bytes`
  alongside `process.stdout_limit_bytes`.
- **ExternalSecret missing `provider`:** Ensure `list` permission on
  `secretstores`/`clustersecretstores`; only the single top-level key under
  `spec.provider` is read.

## Dependencies

| Dependency | Version or contract | Where pinned |
|---|---|---|
| `github.com/eshu-hq/eshu-sdk/collector` | Exact pin in `go.mod` | [go.mod](../go.mod) |
| `github.com/eshu-hq/eshu-sdk/factschema` | Exact pin in `go.mod` | [go.mod](../go.mod) |
| `github.com/eshu-hq/eshu-sdk/otel` | Exact pin in `go.mod` | [go.mod](../go.mod) |
| `github.com/eshu-hq/eshu-sdk/runtimecontract` | Exact pin in `go.mod` | [go.mod](../go.mod) |
| Host protocol | `collector-sdk/v1alpha1` (`v1alpha3` cursor extension), `process` adapter | [manifest.yaml](../manifest.yaml), `cursor.go` |
| Eshu core compatibility | `>=0.1.1 <0.2.0` | [manifest.yaml](../manifest.yaml) |
| Producer identity | `dev.eshu.collector.kubernetes-live`, version `0.3.3` | [manifest.yaml](../manifest.yaml) |

## Release

Run `make ci` before tagging (runs `make lint`, `make test`, `make race`).
Tag `v<manifest version>` on protected `main` to publish
`ghcr.io/eshu-hq/eshu-collector-kubernetes-live` with provenance and SBOM
attestations. Keep manifest version, git tag, and pinned image digest aligned.
