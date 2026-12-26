# Release

```bash
make ci
```

`make ci` runs `make lint`, `make test`, and `make race` (see
[Makefile](../../Makefile)): vet, lint and format checks, module
drift, no `replace` directives, the 500-line file cap, the full
test suite, and the race suite with the coverage floor read from
CI. Proof carried by the test suite includes full-harness
conformance for `kubernetes_live.*` facts including `pod_template`
(`TestExtractedPayloadsPassConformance`), pack-schema conformance
for all 27 emitted kinds, synthetic-fixture conformance for
`k8s_rbac_role`, `k8s_rbac_binding`, and
`eks_pod_identity_association`, and full-harness conformance plus a
redaction canary across the ten core Kubernetes object kinds, the
three optional-CRD kinds (`external_secret`, `gateway_route`, and
`gitops_application`), and the `platform_resource` kind.

Releases: push a `v*` tag that matches `metadata.version` in
[manifest.yaml](../../manifest.yaml) on the protected `main` head;
the release workflow builds, signs, and attests the image. A tag
on any other commit fails before anything builds or pushes.

Before tagging, run the local gate from
[CONTRIBUTING.md](../../CONTRIBUTING.md) and re-read
[manifest.yaml](../../manifest.yaml): the manifest version, the
git tag, and the pinned image digest must agree.
