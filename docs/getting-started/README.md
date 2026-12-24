# Getting started

Hi! In about a minute you can watch this collector turn
live Kubernetes cluster metadata, or a recorded cassette file into facts for Eshu. It only collects and
returns evidence; the Eshu host validates the result and stores it.
Nothing is stored (or changed) here.

## Run it once

The repo ships a sanitized replay fixture, so the first run needs no
cluster and no credentials:

```bash
go run ./cmd/collector --sdk-stdio < testdata/quickstart-request.json
```

The request replays `collector/testdata/replay-single-cluster.json` (a
checked-in cassette, zero secrets) and the binary writes one
`collector-sdk/v1alpha1` result with two facts to stdout. It exits 0;
anything else means the run, not the cluster, is broken.

Against a live cluster instead, point the process at one with
`KUBECONFIG` (or run it in-cluster) and send a claim shaped like
[config.example.yaml](../../config.example.yaml):

```bash
go build -o /tmp/collector ./cmd/collector
/tmp/collector --sdk-stdio < /tmp/live-request.json
```

No cluster handy? Cassette replay serves a recorded snapshot with no credentials; see [Configuration](../reference/configuration.md). Replay proves only the recorded shape, never live access.

## What just happened?

The host runs one *claim* (one bounded request to collect one scope)
per process invocation: one `collector-sdk/v1alpha1` request on
stdin, one result full of typed *facts* on stdout. Eshu can then
answer what is running where and which identities those workloads use. The picture and the step-by-step flow live
in [Diagrams](../diagrams/README.md) and
[Architecture](../architecture/README.md).

## Where next?

- Every knob: [Configuration](../reference/configuration.md)
- What comes out: [Facts](../reference/facts.md)
- Least privilege first: [RBAC manifest](../../deploy/rbac-readonly.yaml)
- Day-2 work: [Operate](../guides/operate.md)
- New words and boundaries: [Concepts](../concepts/README.md)
