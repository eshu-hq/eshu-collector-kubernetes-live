# Changelog

## [0.3.3] - Unreleased

### Changed

- `manifest.yaml` declares `spec.consumerContracts.reducer.phases`
  (`kubernetes_correlation`, `secrets_iam_trust_chain`), the core reducer
  phases that consume the `kubernetes_live.*` facts.
- The manifest artifact gate accepts any lowercase `@sha256:<64 hex>`
  digest instead of only the all-zero placeholder, so a published image
  digest can be committed. `collector seed --image-ref` still stamps the
  deployed digest.

## [0.3.2] - 2026-12-28

### Added

- Bounded, opt-in Crossplane managed-resource reads. A new
  `platform_resources.crossplane_managed_resources` activation setting
  takes an explicit `<group>/<resource>` allowlist (for example
  `iam.aws.upbound.io/roles`) and defaults to empty. When a Composite
  references an allowlisted managed resource in `spec.resourceRefs`
  (Crossplane v1) or `spec.crossplane.resourceRefs` (Crossplane v2), the
  collector reads that one object with a `GET` by name — never a `LIST`
  or `WATCH` — and emits it as a `kubernetes_live.platform_resource` fact
  whose `correlation_anchors` carry `status.atProvider.arn` when it is an
  AWS ARN. References are deduplicated and capped per Composite (32) and
  per scan (256). A forbidden, missing, or over-cap reference becomes a
  `crossplane_managed_resources` coverage warning and a counter in the
  operator log; it never fails the scan. No `spec.forProvider` or other
  `status.atProvider` field is read, and the fact schema is unchanged.
- The platform acceptance rules now admit the dynamic resource `roles`
  under Upbound AWS provider-family groups (`<service>.aws.upbound.io`
  and `<service>.aws.m.upbound.io`) so an Upbound IAM Role managed
  resource can be emitted. `roles` stays denied under every other group,
  and `secrets` and all other denied resources stay denied everywhere.
