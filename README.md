# eshu-collector-kubernetes-live

In a nutshell: this collector reads live Kubernetes cluster
metadata and hands Eshu evidence about workloads, namespaces,
service accounts, and access rules in one cluster. Eshu can then
answer what is running where and which identities those workloads
use. The collector only collects and returns evidence; it doesn't
store anything itself and never changes the cluster.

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

## When not to use it

- Don't use it to change a cluster. It only lists objects.
- Don't use it to read Secret or ConfigMap contents.
  Those payloads are excluded by design.
- Don't use one activation for many clusters.
  One target covers one cluster; a claim whose scope matches no
  target is rejected instead of scanning the wrong cluster.
- Don't use cassette replay to prove live access.
  Replay needs no credentials and proves only the recorded shape.

## How Eshu runs it

The host runs one claim per process invocation.
With no arguments (or `--sdk-stdio`) the binary reads one
`collector-sdk/v1alpha1` request from stdin and writes one result
to stdout. The host owns claims and commits; this binary never
commits facts itself.

## Try it with no cluster

```bash
go run ./cmd/collector --sdk-stdio < testdata/quickstart-request.json
```

The committed fixture replays a sanitized cassette
(`collector/testdata/replay-single-cluster.json`, zero secrets) and the
binary writes one `collector-sdk/v1alpha1` result with two facts to
stdout, exiting 0. The full walkthrough lives in
[Getting started](docs/getting-started/README.md).

## Least privilege

[deploy/rbac-readonly.yaml](deploy/rbac-readonly.yaml) is the grant to
apply: one `ServiceAccount`, one list-only `ClusterRole`, and the
`ClusterRoleBinding` between them. The collector only ever issues `List`
calls, never touches the Secrets API, and needs no write verb. For EKS
targets the AWS identity also needs `eks:DescribeCluster` (plus
`sts:AssumeRole` when `assume_role` is set); every other credential
arrives by environment, documented in the
[environment-variable table](docs/reference/configuration.md#environment-variables).

## Documentation

Start at the [docs index](docs/README.md). Shortcuts people use most:

| Page | What you'll find there |
|---|---|
| [Getting started](docs/getting-started/README.md) | Run it once, see facts come back |
| [Configuration](docs/reference/configuration.md) | Every config field, credentials, and the claim budget |
| [Facts](docs/reference/facts.md) | The fact kinds it emits, mirroring the manifest |
| [Diagrams](docs/diagrams/README.md) | Every diagram, with captions and text versions |

## Related repos

- [eshu](https://github.com/eshu-hq/eshu), Eshu core
- [eshu-sdk](https://github.com/eshu-hq/eshu-sdk), collector and fact-schema contracts
- [eshu-deploy](https://github.com/eshu-hq/eshu-deploy), deployment charts and activations
- [Collector authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md) and [Community extension authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/extend/community-extension-authoring.md), the canonical collector and protocol docs
- [Collector and Reducer Readiness](https://github.com/eshu-hq/eshu/blob/main/docs/public/reference/collector-reducer-readiness.md), [Start Here](https://github.com/eshu-hq/eshu/blob/main/docs/public/start-here.md), and the 31-repo [Repository Map](https://github.com/eshu-hq/eshu/blob/main/REPOSITORIES.md).


Exact `go.mod` pins: `github.com/eshu-hq/eshu-sdk/collector v0.2.0-rc.4.0.20261212183559-4e8a70ed2784` and
`github.com/eshu-hq/eshu-sdk/factschema v0.1.0-rc.27`. Proof carried by the
test suite includes full-harness conformance for `kubernetes_live.*` facts
including `pod_template` (`TestExtractedPayloadsPassConformance`),
pack-schema conformance for all 27 emitted kinds, synthetic-fixture
conformance for `k8s_rbac_role`, `k8s_rbac_binding`, and
`eks_pod_identity_association`, and full-harness conformance plus a
redaction canary for the ten object kinds added in #39, the three
optional-CRD kinds added in #40, and the platform resource kind added
in #48
(`TestNewObjectKindsPassConformance`, `TestRedactionCanaryNeverLeaks`). In a pod template,
`containers.env_from_secret` is only a yes/no flag that a container
references secret-backed environment; it never carries a value.

## Development

Run `make ci` to check a change the way CI does.

## Contributing, security, and license

See [CONTRIBUTING.md](CONTRIBUTING.md) before opening a change.
There's no `SECURITY.md` in this repo.
Licensed under MIT; see [LICENSE](LICENSE).
