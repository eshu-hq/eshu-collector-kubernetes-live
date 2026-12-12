# Facts

You'll be able to answer what is running where and which
identities those workloads use.

The table below mirrors `spec.emittedFacts` in
[manifest.yaml](../../manifest.yaml); update this table in the same
change as the manifest. That file declares 26 fact kinds with
`reported` confidence (the cluster API reported it).
`kubernetes_live.pod_template` is at schema `1.4.0`; the other
twenty-five are at `1.0.0`.

| Fact kind | What you get |
|---|---|
| `kubernetes_live.pod_template` | The pod shape a workload asks Kubernetes to run, its node, the Secret, ConfigMap, and volume-claim names it references, resource requests and limits, and security posture |
| `kubernetes_live.relationship` | One link between two Kubernetes objects |
| `kubernetes_live.warning` | Part of the cluster could not be read fully |
| `kubernetes_live.namespace` | One namespace seen in the cluster |
| `kubernetes_live.service` | One Service: type, ports, selector, load balancer |
| `kubernetes_live.ingress` | One Ingress: class, hosts, paths, TLS Secret names |
| `kubernetes_live.node` | One node: provider ID, instance type, zone, readiness |
| `kubernetes_live.persistent_volume_claim` | One volume claim: class, size, phase |
| `kubernetes_live.persistent_volume` | One volume: class, size, claim, CSI handle |
| `kubernetes_live.config_map_metadata` | One ConfigMap's key names (never values) |
| `kubernetes_live.secret_metadata` | One Secret a workload, Ingress, ExternalSecret, or SecretProviderClass names (never read) |
| `kubernetes_live.network_policy` | One network policy: selector, types, rule counts |
| `kubernetes_live.hpa` | One autoscaler: target and replica bounds |
| `kubernetes_live.pdb` | One disruption budget: selector and health counts |
| `kubernetes_live.external_secret` | One ExternalSecret or SecretProviderClass: store, remote key paths, target Secret names (never values) |
| `kubernetes_live.gateway_route` | One Gateway API HTTPRoute or GRPCRoute: hosts, paths, parent Gateways, backends |
| `kubernetes_live.gitops_application` | One Argo CD Application or ApplicationSet, or Flux Kustomization or HelmRelease: source, revisions, sync and health |
| `k8s_service_account` | One service account (a workload identity) |
| `k8s_rbac_role` | One RBAC role: a set of allowed actions |
| `k8s_rbac_binding` | One binding of a role to identities |
| `k8s_workload_identity_use` | A workload using a cloud identity |
| `k8s_gcp_workload_identity_binding` | A service account bound to a Google Cloud identity |
| `k8s_service_account_token_posture` | How a service account token is mounted and exposed |
| `eks_irsa_annotation` | An EKS annotation that links a service account to an AWS role |
| `eks_pod_identity_association` | An EKS Pod Identity link for a service account |
| `secrets_iam_coverage_warning` | Secrets or IAM coverage was partial for this scope |

## Optional CRD facts

The last three `kubernetes_live.*` kinds above come from custom
resources a cluster may not have. The collector asks API discovery
which ones are served before listing anything:

- Not installed: skipped, with no warning and no partial flag.
- Forbidden, or discovery for that group failed: one scoped
  `kubernetes_live.warning` (`forbidden_resource` or
  `discovery_failed`) and a partial generation; everything else
  still commits.
- External Secrets is read at `external-secrets.io/v1` when served,
  and at `v1beta1` only when `v1` is not, so one object is never
  collected twice. The object ID includes the version, so an upgrade
  from `v1beta1` to `v1` gives the same object a new ID.

An ExternalSecret does not name its provider, so the collector
reads it from the SecretStore or ClusterSecretStore its
`secretStoreRef` names (an omitted kind means `SecretStore`, looked
up in the ExternalSecret's own namespace). Only the single top-level
key under the store's `spec.provider` is read, lowercased: `aws`,
`vault`, `gcpsm`, `azurekv`, and so on. `provider` is left out when
the store is missing, unserved, or forbidden, when `spec.provider`
has zero or several keys, when the ExternalSecret's per-entry
`sourceRef` stores name different providers, or when a reference
names a generator or an unknown store kind. Stores are listed only when an ExternalSecret
needs one, and emit no fact of their own.

Each Secret an ExternalSecret or SecretProviderClass writes also
gets a `kubernetes_live.secret_metadata` fact with
`observation_source: inferred_ref`. Repository and destination URLs,
and every Flux chart reference, lose userinfo, the whole query
string, the fragment, and path `;` parameters before they are
emitted. A bare chart name such as `redis` is kept as written. A
value that carries an `@` or `%40` anywhere outside the userinfo,
including inside the query, fragment, or a `;` parameter, or that
cannot be parsed, is dropped. Templates, Helm values, provider
parameters other than object names, and condition messages are
never read. Neither is anything under a store's `spec.provider`
beyond its key name.

A route's TLS Secret names come from the listeners of its parent
Gateways: only the named listener's when the parent reference sets
`sectionName`, otherwise every listener's. A parent reference with
an explicit empty `group` (a GAMMA mesh `Service` parent) keeps
`group: ""` instead of the Gateway API default.

New to the words *fact* and *claim*? [Concepts](../concepts/README.md) defines them in plain language.
