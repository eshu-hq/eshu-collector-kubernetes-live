# Configuration

Start from [config.example.yaml](../../config.example.yaml), which
shows both the live and cassette forms. The host forwards the
activation `config` object as the request config, either one
target object or `{"targets":[...]}` matched by claim scope.
Host-minted `host_*` keys are accepted and ignored; any other
unknown top-level key fails closed without naming the key.

| Name | Required | Default | What it does |
|---|---|---|---|
| `host.sourceSystem` | Yes in the example | `kubernetes_live` | Source system recorded on facts |
| `host.scope.kind` | Yes in the example | `cluster` | Host scope kind; its ID derives from `cluster_id` |
| `process.stdout_limit_bytes` | No | Host default `4194304`; example `67108864` | Host cap on result size; raise with `max_result_bytes` |
| `config.cluster_id` | Yes per target | None | Durable cluster identity; part of every fact key, choose once |
| `config.source_uri` | Yes per target | None | Credential-free source address recorded on every fact |
| `config.display_name` | No | Empty | Operator-facing cluster label |
| `config.provider` | No | Empty | Provider label such as `eks`, `gke`, `aks`, or `kind` |
| `config.environment` | No | Empty | Operator-declared environment label |
| `config.gcp_workload_pool` | No | Empty | GKE Workload Identity pool; enables GCP binding facts |
| `config.fencing_token` | No | Claim token wins | Ordering token so a stale run can't replace newer facts |
| `config.aws.region` | Required with `config.eks` | None | AWS region for `eks:DescribeCluster` and STS token presigning; `aws` and `eks` must be set together |
| `config.aws.assume_role.mode` | Required with `assume_role` | None | Cross-account role mode; only `central_assume_role` is supported (static keys are rejected) |
| `config.aws.assume_role.role_arn` | Required with `assume_role` | None | IAM role ARN (`arn:aws:iam::...` or `arn:aws-us-gov:iam::...`) assumed before describing the cluster |
| `config.aws.assume_role.external_id` | Required with `assume_role` | None | External ID passed to `sts:AssumeRole`; never echoed in errors, logs, or facts |
| `config.eks.cluster_name` | Required with `config.aws` | None | Amazon EKS cluster name passed to `eks:DescribeCluster` and bound to presigned STS bearer tokens |
| `config.platform_resources.argocd` | No | `true` | Set `false` to skip Argo CD AppProjects: no discovery, list, or fact |
| `config.platform_resources.crossplane` | No | `true` | Set `false` to skip Crossplane Configurations, ProviderConfigs, Claims, and composite resources |
| `config.platform_resources.karpenter` | No | `true` | Set `false` to skip Karpenter NodePools and EC2NodeClasses |
| `config.platform_resources.grafana` | No | `true` | Set `false` to skip Grafana Operator dashboards and folders |
| `config.cassette_file` | Alternative to targets | None | Recorded snapshot to replay; can't combine with live targets |
| `config.limits.max_records_per_claim` | No | `50000` | Maximum facts in one claim |
| `config.limits.max_payload_bytes` | No | `1048576` | Maximum bytes in one fact payload |
| `config.limits.max_result_bytes` | No | `3145728` | Maximum bytes in the result written to stdout |
| `config.limits.claim_timeout_seconds` | No | `300` | Maximum wall-clock seconds for one claim |

Limits accept `snake_case` or `camelCase` keys; the target's own
values win, then the top-level `limits` object, then the defaults.
Values are clamped to ceilings in code (1,000,000 records, 16 MiB
payload, 256 MiB result, 3,600 seconds).

One correction to an older claim in these docs: config holds no
secrets, but not every value stays out of facts or logs. `cluster_id`
anchors the fact scope and forms part of every fact key, `source_uri`
is recorded on facts after sanitization (credentials are stripped
first), and failed EKS auth writes a structured JSON log line to
stderr carrying `cluster_id`, `aws_region`, `eks_auth_stage`, and the
error. What never appears in facts, logs, or statuses is any
credential, bearer token, or `external_id`.

## Credentials and least privilege

Targets without `aws`/`eks` blocks take cluster credentials from the
process environment only: an explicit `KUBECONFIG` file wins,
otherwise the in-cluster service account token. When neither exists,
the claim fails closed with a retryable error rather than guessing.

Targets with `aws` and `eks` blocks authenticate to Amazon EKS without
a kubeconfig: the collector loads ambient AWS credentials (such as
IRSA), optionally assumes the configured `central_assume_role` role
and checks `sts:GetCallerIdentity` against the role's account, calls
`eks:DescribeCluster` for the HTTPS endpoint and PEM CA, and signs
short-lived `k8s-aws-v1` STS bearer tokens refreshed before expiry.
`aws` and `eks` must be set together (setting only one fails closed),
and unknown keys under either block fail closed without naming the key.
An EKS target never falls back to `KUBECONFIG` or in-cluster
credentials; any auth failure returns a retryable error and logs the
failed stage as structured JSON on stderr. Grant the AWS identity
`eks:DescribeCluster` and map it to a read-only EKS access entry or
Kubernetes RBAC role matching the list below. No secret travels in
activation config, facts, source URIs, logs, or statuses.

The live backend only lists objects: namespaces, pods, workloads
(Deployments, ReplicaSets, StatefulSets, DaemonSets, Jobs,
CronJobs), Services, Ingresses, ServiceAccounts, Roles,
ClusterRoles, RoleBindings, ClusterRoleBindings, Nodes,
PersistentVolumes, PersistentVolumeClaims, ConfigMaps,
NetworkPolicies, `autoscaling/v2` HorizontalPodAutoscalers, and
`policy/v1` PodDisruptionBudgets. When the cluster serves them, it
also lists `externalsecrets`, `secretstores`, and the
cluster-scoped `clustersecretstores` (`external-secrets.io`),
`secretproviderclasses` (`secrets-store.csi.x-k8s.io`), `gateways`,
`httproutes`, and `grpcroutes` (`gateway.networking.k8s.io`),
`applications` and `applicationsets` (`argoproj.io`),
`kustomizations` (`kustomize.toolkit.fluxcd.io`), and
`helmreleases` (`helm.toolkit.fluxcd.io`). This repo ships no RBAC
manifest, so grant the collector identity only `list` on that
read-only set and stop there; it needs no write verbs.

- **Secrets: grant nothing.** The collector never calls the Secrets
  API. `kubernetes_live.secret_metadata` facts are inferred from the
  Secret names that pods, pod templates, Ingress TLS blocks,
  ExternalSecret targets, and SecretProviderClass `secretObjects`
  reference (`observation_source: inferred_ref`).
- **ConfigMaps: `list` returns the data.** Kubernetes has no
  key-names-only list, so the API server sends ConfigMap values to
  the collector process. The collector keeps only the key names and
  never copies, logs, or emits a value. Leave `configmaps` out of the
  grant if the process must not receive those bytes; the family then
  reports a `forbidden_resource` warning.
- A family the identity cannot list (`forbidden_resource`) or the
  cluster does not serve (`resource_unavailable`, for example no
  `autoscaling/v2`) marks the generation partial with a scoped
  warning; the rest of the snapshot still commits.
- **SecretStores and ClusterSecretStores: `list` returns the whole
  spec.** The collector lists them only when an ExternalSecret needs
  its provider, and keeps only each store's name and the single
  top-level key under `spec.provider` (`aws`, `vault`, `gcpsm`, ...).
  Regions, role ARNs, auth blocks, secret references, CA bundles, and
  server URLs are never copied, logged, or emitted. A cluster that
  runs External Secrets without this grant reports a
  `forbidden_resource` warning for `secretstores` or
  `clustersecretstores` and a partial generation, and its
  `kubernetes_live.external_secret` facts carry no `provider`.
- An optional CRD family the cluster does not serve at any supported
  version is skipped silently: no warning and no partial generation.
  A forbidden discovery lookup or list is a `forbidden_resource`
  warning, and a failed group discovery (for example a broken
  aggregated APIService) is a `discovery_failed` warning for that
  family only.
- **Platform controllers** (Argo CD, Crossplane, Karpenter, Grafana
  Operator) are on by default: the collector reads what discovery
  reports and the identity may list, and a family you switch off with
  `platform_resources` is never probed. Grant `get` and `list` on the
  resources you want covered: `appprojects` in `argoproj.io`;
  `configurations` in `pkg.crossplane.io`; `providerconfigs` in each
  provider group; `compositeresourcedefinitions` in
  `apiextensions.crossplane.io` plus the Claim and composite
  resources it declares; `nodepools` in `karpenter.sh`;
  `ec2nodeclasses` in `karpenter.k8s.aws`; and `grafanadashboards` and
  `grafanafolders` in `grafana.integreatly.org`. A resource left out
  is a `forbidden_resource` warning for that family and a partial
  generation; the rest of the snapshot still commits. Never grant
  Secrets: a ProviderConfig contributes only the name of the Secret
  it references.

## Claim budget

One claim is bounded by the limits above (defaults: 50,000
records, 1,048,576 payload bytes, 3,145,728 result bytes, 300
seconds). The collector stops starting work just before the
deadline and returns retryable `claim_deadline_exceeded` with no
facts. A result over budget fails terminal with
`result_budget_exceeded` instead of letting the host drop an
oversized result. If a big cluster keeps hitting the result
budget, raise `max_result_bytes` together with the host's
`process.stdout_limit_bytes`.

---

Looking for what comes out the other side? See [Facts](facts.md).
Stuck on a value? [Troubleshoot](../guides/troubleshoot.md) covers
the failures people hit most.
