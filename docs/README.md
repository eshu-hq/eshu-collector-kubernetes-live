# Documentation

Welcome! These docs explain the kubernetes live collector in friendly terms:
what it does, how to run it, and how to look after it. New here? Start
with [Getting started](getting-started/README.md), then keep
[Concepts](concepts/README.md) nearby while the vocabulary is new.

| Section | What you'll find there |
|---|---|
| [Getting started](getting-started/README.md) | Run it once, see facts come back |
| [Seed and install](guides/seed-and-install.md) | Install the component or pin its image |
| [Operate](guides/operate.md) | Watch it while it runs |
| [Troubleshoot](guides/troubleshoot.md) | Fix a failed, empty, or wrong-looking claim |
| [Release](guides/release.md) | Cut a new version |
| [Concepts](concepts/README.md) | What this is, why it exists, and its boundaries |
| [Configuration](reference/configuration.md) | Every config field, credentials, claim budget |
| [Facts](reference/facts.md) | The fact kinds it emits, mirroring the manifest |
| [Architecture](architecture/README.md) | Where it sits and how one claim flows |
| [Diagrams](diagrams/README.md) | Every diagram in one place, with text versions |

Writing a collector of your own, or checking the protocol this one speaks?
The canonical docs live in Eshu core:
[Collector authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/guides/collector-authoring.md)
and [Community extension authoring](https://github.com/eshu-hq/eshu/blob/main/docs/public/extend/community-extension-authoring.md).
Contributing to this repo is covered by the root
[CONTRIBUTING.md](../CONTRIBUTING.md).
