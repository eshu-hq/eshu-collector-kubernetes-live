# Facts

You'll be able to answer what is running where and which
identities those workloads use.

The table below mirrors `spec.emittedFacts` in
[manifest.yaml](../../manifest.yaml); update this table in the same
change as the manifest. That file declares 27 fact kinds with
`reported` confidence (the cluster API reported it).
`kubernetes_live.pod_template` is at schema `1.4.0`; the other
twenty-six are at `1.0.0`.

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
| `kubernetes_live.platform_resource` | One platform controller resource: an Argo CD AppProject, a Crossplane Configuration, ProviderConfig, Claim, or composite resource, a Karpenter NodePool or EC2NodeClass, or a Grafana dashboard or folder: identity, labels, condition type, status, and reason, and a small typed summary (never a spec, Secret value, or dashboard JSON) |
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

The last four `kubernetes_live.*` kinds above come from custom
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

## Platform resource facts

`kubernetes_live.platform_resource` covers four controller families.
Each family is on by default and appears only when API discovery says
the cluster serves it and the identity may list it; set
`platform_resources.<family>: false` on a target to skip one with no
discovery or list call; a missing CRD is skipped silently and
a forbidden one is a scoped warning, as for the other optional kinds.

| `family` | Resources read | Summary fields |
|---|---|---|
| `argocd` | `argoproj.io` `appprojects` | allowed source repository patterns (credentials stripped), counts of destinations, roles, and cluster resource whitelist entries |
| `crossplane` | `pkg.crossplane.io` `configurations`; every `providerconfigs` in a provider group; every Claim and composite resource a CompositeResourceDefinition declares | package reference, the credentials Secret's **name** (never the key, namespace, or value), the bound Claim or composite resource name, and the provider config name |
| `karpenter` | `karpenter.sh` `nodepools`; `karpenter.k8s.aws` `ec2nodeclasses` | node class reference, requirement and limit key names, consolidation policy, AMI selector alias, node role name |
| `grafana` | `grafana.integreatly.org` `grafanadashboards`, `grafanafolders` | dashboard UID, folder reference, instance selector labels |

Every fact also carries the object identity, its labels, and each
condition's `type`, `status`, and `reason`. These are never read:
condition messages, any `spec` beyond the fields above, Secret data,
Argo CD role names, policies, and JWT tokens, the AppProject
description (free text can hold a credential), node user data, and
dashboard JSON, content, and datasource settings. Repository and
package URLs lose userinfo, the query string, and the fragment.
`ApplicationSet` stays a `kubernetes_live.gitops_application` fact.

Crossplane ProviderConfigs are looked for only in provider API groups:
one label before `.upbound.io` or `.crossplane.io`, optionally followed
by `.m` (`aws.upbound.io`, `kubernetes.crossplane.io`,
`aws.m.upbound.io`). Provider-family groups such as
`ec2.aws.upbound.io` hold managed resources, not ProviderConfigs, so
they are not probed. At most 32 provider groups and 100
XRD-declared resources are read per claim; more is a
`partial_list` warning.

Claims and composite resources come only from XRDs, and each one must
pass the same rules the reducer applies before it is listed: a custom
API group (not a core, built-in, or other-platform group), a resource
that is not a core or reserved Kubernetes resource (never `secrets`,
`roles`, `configmaps`, and the like), and a PascalCase Kind of at most
63 characters. An XRD that fails them is never listed; the collector
logs a probe with outcome `rejected` for it. `dependsOn` package
references are not collected: they live in package metadata, not on the
Configuration object.

New to the words *fact* and *claim*? [Getting started](../getting-started/README.md#what-just-happened) defines them in plain language.
