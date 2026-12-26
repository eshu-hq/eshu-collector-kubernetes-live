# Getting started

In about a minute you can watch this collector turn a recorded
Kubernetes cluster snapshot into typed facts for Eshu. It only
collects and returns evidence; the Eshu host validates the result and
stores it. Nothing is stored (or changed) here.

## Run it once

You need Go at the version in `go.mod`. From the repository root:

```bash
go build -o /tmp/collector ./cmd/collector
/tmp/collector --sdk-stdio < examples/quickstart-request.json
```

[examples/quickstart-request.json](../../examples/quickstart-request.json)
is a complete host request: one claim for the scope
`kubernetes_live:replay-single`, the collector's contract, and a config that
replays [the checked-in cassette](../../kuberneteslive/testdata/replay-single-cluster.json).
It needs no cluster and no credentials. The cassette path is relative, so run
the command from the repository root. The command exits 0, logs one claim
line to stderr, and writes one JSON result to stdout with
`"state":"complete"` and two facts. To list the fact kinds:

```bash
/tmp/collector --sdk-stdio < examples/quickstart-request.json \
  | jq '{state, facts: [.facts[].kind]}'
```

Replay proves only the recorded shape, never live access.

## Point it at a real cluster

Replace `config` in the request with one target (see
[Configuration](../reference/configuration.md) and
[config.example.yaml](../../config.example.yaml)):

```json
{ "cluster_id": "my-cluster", "source_uri": "https://kubernetes.default.svc" }
```

Then give the process cluster credentials: set `KUBECONFIG` to a kubeconfig
file, or run it under a service account in the cluster. Grant that identity
the read-only role in
[Read-only Kubernetes RBAC](../reference/kubernetes-readonly-rbac.md). With
neither credential source, the claim fails closed with a retryable error.

## What just happened?

The host runs one *claim* (one bounded request to collect one scope) per
process invocation: one `collector-sdk/v1alpha1` request on stdin, one result
full of typed *facts* on stdout. A *fact* is one small, typed piece of
evidence, and the *host* is the Eshu process that starts this collector, sends
it a claim, and stores the result. Evidence here is metadata only: names,
shapes, and links, never Secret values or ConfigMap payloads. The picture and
the step-by-step flow live in [Diagrams](../diagrams/README.md) and
[Architecture](../architecture/README.md).

## Where next?

- Every knob: [Configuration](../reference/configuration.md)
- What comes out: [Facts](../reference/facts.md)
- Installing and running it: [Seed and install](../guides/seed-and-install.md), [Operate](../guides/operate.md), [Troubleshoot](../guides/troubleshoot.md)
- How a collector is wired to Eshu: the [collector authoring guide](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md) and the [SDK wiring guide](https://github.com/eshu-hq/eshu-sdk/blob/main/docs/guides/wire-up-a-collector.md)
