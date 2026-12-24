# Documentation

These docs cover the Kubernetes live collector: what it does, how to run
it, and how to look after it. New here? Start with
[Getting started](getting-started/README.md).

| Page | What you'll find there |
|---|---|
| [Getting started](getting-started/README.md) | Run it once from a committed fixture, then point it at a cluster |
| [Configuration](reference/configuration.md) | Every config field, credentials, environment variables, claim budget |
| [Read-only Kubernetes RBAC](reference/kubernetes-readonly-rbac.md) | The `ClusterRole` the collector needs, and what it never reads |
| [Facts](reference/facts.md) | The fact kinds it emits, mirroring the manifest |
| [Architecture](architecture/README.md) | Where it sits, how one claim flows, the trust boundary |
| [Diagrams](diagrams/README.md) | Every diagram in one place, with text versions |
| [Seed and install](guides/seed-and-install.md) | Install the component or pin its image |
| [Operate](guides/operate.md) | Watch it run, and what it depends on |
| [Troubleshoot](guides/troubleshoot.md) | A claim failed, came back empty, or looks wrong |
| [Release](guides/release.md) | Cut a new version |

Contributing? Read [CONTRIBUTING.md](../CONTRIBUTING.md).

The collector protocol and SDK wiring are documented once, upstream: the
[collector authoring guide](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md)
in Eshu and the
[SDK wiring guide](https://github.com/eshu-hq/eshu-sdk/blob/main/docs/guides/wire-up-a-collector.md).
