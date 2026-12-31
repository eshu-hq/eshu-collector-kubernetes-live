# eshu-collector-kubernetes-live

This collector reads live Kubernetes cluster
metadata and hands Eshu evidence about workloads, namespaces,
service accounts, and access rules in one cluster. In Eshu's
context graph and supply-chain story, this collector supplies the
live cluster evidence (running workloads, container image digests,
GitOps sources, and RBAC or cloud identities) that Eshu links back
to repositories, dependencies, and cloud infrastructure. The
collector only collects and returns evidence; it doesn't store
anything itself and never changes the cluster.

```mermaid
flowchart LR
    K[Kubernetes API, or a cassette file] --> C[This collector]
    C --> H[Eshu host process]
    H --> E[Eshu core]
```

In text: Kubernetes API (or a recorded cassette file) -> this
collector -> Eshu host process -> Eshu core.

## When to use it

Use it when Eshu needs current evidence about one Kubernetes
cluster: workloads and their pod shapes, namespaces, Services,
Ingresses, nodes, storage, ConfigMap and Secret metadata, network
policies, autoscalers, disruption budgets, service accounts, RBAC
roles and bindings, and cloud identity links such as EKS IRSA, EKS
Pod Identity, and GKE Workload Identity. When the cluster has them
installed, it also reads External Secrets and Secrets Store CSI
bindings, Gateway API routes, Argo CD and Flux applications, and
platform controller resources: Argo CD AppProjects, Crossplane
Configurations, ProviderConfigs, Claims and composite resources,
Karpenter NodePools and EC2NodeClasses, and Grafana Operator
dashboards and folders (metadata only). Each of the four platform
families can be switched off per target with `platform_resources`.
When the operator allowlists a Crossplane managed resource (for
example `iam.aws.upbound.io/roles`) in
`platform_resources.crossplane_managed_resources`, a managed resource
a Composite references is also read with a bounded `GET` by name and
its `status.atProvider.arn` becomes a correlation anchor; the
allowlist defaults to empty, which makes no such calls.

## When not to use it

- Don't use it to change a cluster. It only reads objects (lists, plus
  bounded named `GET`s for operator-allowlisted Crossplane managed
  resources).
- Don't use it to read Secret or ConfigMap contents.
  Those payloads are excluded by design.
- Don't use one activation for many clusters.
  One target covers one cluster; a claim whose scope matches no
  target is rejected instead of scanning the wrong cluster.
- Don't use cassette replay to prove live access.
  Replay needs no credentials and proves only the recorded shape.

## Quickstart

No cluster or credentials needed. This replays a checked-in recorded
snapshot (a cassette) through the same binary the Eshu host runs. From
the repository root:

```bash
go build -o /tmp/collector ./cmd/collector
/tmp/collector --sdk-stdio < examples/quickstart-request.json
```

The command exits 0, logs one claim line to stderr, and writes one JSON
result to stdout with `"state":"complete"` and two typed facts,
`kubernetes_live.pod_template` and `kubernetes_live.relationship`. To see
just the summary, pipe stdout through `jq '{state, facts: [.facts[].kind]}'`.
The cassette path in the request is relative, so run it from the repository
root. Replay proves only the recorded shape, never live access; see
[Deployment](docs/deployment.md#quickstart) for what happened and how
to point it at a real cluster.

## How Eshu runs it

The host runs one claim per process invocation.
With no arguments (or `--sdk-stdio`) the binary reads one
`collector-sdk/v1alpha1` request from stdin and writes one result
to stdout. It also supports the host-owned scope cursor extension
(`config.host_scope_cursor` in / optional top-level `cursor` out,
aligned with `collector-sdk/v1alpha3` semantics) so unchanged clean
cluster snapshots skip redundant fact emission. The host owns claims
and commits; this binary never commits facts itself.

## Environment variables and flags

The collector binary reads `KUBECONFIG` and `COLLECTOR_IMAGE_REF` directly;
`client-go`, the AWS SDK, and `eshu-sdk/otel` read the remaining environment
variables listed below. Everything else about a cluster target lives in the
activation config; see
[Deployment — Configuration](docs/deployment.md#configuration) and
[config.example.yaml](config.example.yaml).

| Name | Used by | What it does |
|---|---|---|
| `KUBECONFIG` | Claim mode, targets without `aws`/`eks` blocks | Path to one kubeconfig file. When set it wins over the in-cluster service account. Not a path list. |
| `COLLECTOR_IMAGE_REF` | `seed` subcommand | Digest-pinned image reference (`name@sha256:<64 hex>`) stamped into the seeded manifest. The `--image-ref` flag wins when both are set. |
| `KUBERNETES_SERVICE_HOST`, `KUBERNETES_SERVICE_PORT` | In-cluster mode | Set by Kubernetes inside a pod; `client-go` reads them to find the API server when `KUBECONFIG` is unset. |
| `AWS_WEB_IDENTITY_TOKEN_FILE`, `AWS_ROLE_ARN`, `AWS_PROFILE`, `AWS_ACCESS_KEY_ID`, and the other standard AWS SDK variables | Targets with `aws`/`eks` blocks only | Read by the AWS SDK for Go v2 default credential chain (for example IRSA), not by this repo. The region comes from `config.aws.region`. |
| `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_PROTOCOL`, `OTEL_EXPORTER_OTLP_INSECURE`, `TRACEPARENT`, `TRACESTATE` | Claim mode (`eshu-sdk/otel` `BootstrapCollector`) | Optional OTLP trace export (`grpc` or `http/protobuf`; set `OTEL_EXPORTER_OTLP_INSECURE=true` for plaintext `host:port`) and W3C trace context fallback when `request.trace_context` is absent. See [Telemetry reference](docs/reference/telemetry.md). |

With neither `KUBECONFIG` nor an in-cluster service account, a live claim
fails closed with a retryable error. A target with `aws` and `eks` blocks
never falls back to either.

| Flag | What it does |
|---|---|
| `--sdk-stdio` | Serve one claim from stdin (the default with no arguments) |
| `seed --dest DIR` | Write the binary and `manifest.yaml` into `DIR` |
| `seed --image-ref REF` | Stamp a digest-pinned image reference into the seeded manifest |

## Required permissions (read-only RBAC)

By default, the collector only issues `list` calls on cluster resources (plus
`get` on `/api`, `/api/*`, `/apis`, and `/apis/*` for API discovery), with one
opt-in exception: when `platform_resources.crossplane_managed_resources` is
explicitly allowlisted, it issues bounded named `get` calls for
Composite-referenced Crossplane managed resources. It never calls `get` on any
other objects, never calls `watch` or any write verb, and never calls the
Secrets API. Apply [deploy/rbac-readonly.yaml](deploy/rbac-readonly.yaml) for a
ready-made read-only `ClusterRole`, `ClusterRoleBinding`, and
`ServiceAccount`. For Amazon EKS targets, the collector's AWS identity also
needs `eks:DescribeCluster` on the target cluster (plus `sts:AssumeRole`
when using `config.aws.assume_role`).

```mermaid
flowchart LR
    Cred["KUBECONFIG, SA, or EKS STS"] --> Client["client-go adapter"]
    Client -->|"list (+ bounded allowlisted GET, no Secrets)"| API["Kubernetes API"]
    API -->|"ok"| Facts["Emit typed facts"]
    API -->|"403 / unserved"| Warn["Partial + warning"]
```

The [RBAC reference](docs/reference/kubernetes-readonly-rbac.md) documents every
rule, what `list` returns vs. what the collector keeps, and the optional
Crossplane grant in
[deploy/rbac-crossplane-dynamic.yaml](deploy/rbac-crossplane-dynamic.yaml).

## Documentation

| Page | What you'll find there |
|---|---|
| [Deployment guide](docs/deployment.md) | Quickstart, install, config, facts, scope cursor, troubleshooting, and release |
| [Read-only RBAC](docs/reference/kubernetes-readonly-rbac.md) | Exact `ClusterRole` YAML and what it leaves out |
| [Telemetry](docs/reference/telemetry.md) | OpenTelemetry bootstrap, `eshu_dp_kubernetes_live_*` metrics, spans, W3C propagation, and canonical `stderr` logging |
| [Contributing](CONTRIBUTING.md) | Local `make ci` checks, CI lanes, and repo rules |

## Related repos

- [eshu](https://github.com/eshu-hq/eshu), Eshu core and [central documentation](https://github.com/eshu-hq/eshu/blob/main/docs/public/index.md)
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk), collector and fact-schema contracts
- [Collector authoring guide](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md) and [SDK wiring guide](https://github.com/eshu-hq/eshu-sdk/blob/main/docs/guides/wire-up-a-collector.md), the protocol and wiring this collector follows
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy), deployment charts and activations
- [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), and the [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).

## What is proven

Exact `go.mod` pins: `github.com/eshu-hq/eshu-sdk/collector v0.6.1-0.20261231031356-9fb3a9305f32`,
`github.com/eshu-hq/eshu-sdk/factschema v0.4.0`,
`github.com/eshu-hq/eshu-sdk/otel v0.1.0`, and
`github.com/eshu-hq/eshu-sdk/runtimecontract v0.5.0`. Proof carried by the
test suite includes full conformance checks for `kubernetes_live.*` facts
including `pod_template` (`TestExtractedPayloadsPassConformance`),
full conformance and pack-schema validation across all 27 emitted kinds
including posture facts (`TestExtractedPosturePayloadsMatchPackSchemas`),
end-to-end HTTP `client-go` conformance (`TestClientGoHTTPAdapterPassesConformance`),
deterministic redacted producer-fixture verification (`TestProducerFixtureConformance`),
synthetic-fixture conformance for `k8s_rbac_role`, `k8s_rbac_binding`, and
`eks_pod_identity_association`, and conformance checks plus a
redaction canary across the ten core Kubernetes object kinds, the three
optional-CRD kinds (`external_secret`, `gateway_route`, and
`gitops_application`), and the `platform_resource` kind
(`TestNewObjectKindsPassConformance`, `TestRedactionCanaryNeverLeaks`). In
a pod template, `containers.env_from_secret` is only a yes/no flag that a
container references secret-backed environment; it never carries a value.

## Development

Run `make ci` to check a change the way CI does, or run the producer-fixture
conformance check directly:

```bash
go test -v -count=1 -run TestProducerFixtureConformance ./...
```

## Contributing, security, and license

See [CONTRIBUTING.md](CONTRIBUTING.md) before opening a change.
Security reporting follows the organization policy in
[SECURITY.md](https://github.com/eshu-hq/.github/blob/main/SECURITY.md).
Licensed under MIT; see [LICENSE](LICENSE).
