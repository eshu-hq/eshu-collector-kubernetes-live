# Read-only Kubernetes RBAC

RBAC is Kubernetes role-based access control: rules that say who may do what.
The collector only lists objects. Across the whole code base it issues
`list` calls (plus API discovery) and nothing else: no `get`, no `watch`, no
`create`, `update`, `patch`, or `delete`. It never calls the Secrets API.
[deploy/rbac-readonly.yaml](../../deploy/rbac-readonly.yaml) is a
ready-to-apply `ServiceAccount`, `ClusterRole`, and `ClusterRoleBinding` that
grants exactly that and nothing more.

```bash
kubectl apply -f deploy/rbac-readonly.yaml
```

The file also creates the `eshu` namespace; drop that document if it already
exists, and change the namespace and ServiceAccount name to match where the
collector runs. A test (`TestReadOnlyRBACManifestCoversEveryListedResource`)
checks the manifest against the adapter's optional resource families and a
curated list of the core resources, and fails if a verb other than `list` or a
Secrets resource is added.

## What the ClusterRole grants

Every rule is `verbs: ["list"]`.

| API group | Resources | Always read? |
|---|---|---|
| core (`""`) | `namespaces`, `pods`, `services`, `serviceaccounts`, `nodes`, `persistentvolumes`, `persistentvolumeclaims`, `configmaps` | Yes |
| `apps` | `deployments`, `replicasets`, `statefulsets`, `daemonsets` | Yes |
| `batch` | `jobs`, `cronjobs` | Yes |
| `networking.k8s.io` | `ingresses`, `networkpolicies` | Yes |
| `autoscaling` | `horizontalpodautoscalers` (v2) | Yes |
| `policy` | `poddisruptionbudgets` (v1) | Yes |
| `rbac.authorization.k8s.io` | `roles`, `clusterroles`, `rolebindings`, `clusterrolebindings` | Yes |
| `external-secrets.io` | `externalsecrets`, `secretstores`, `clustersecretstores` | When the cluster serves it |
| `secrets-store.csi.x-k8s.io` | `secretproviderclasses` | When served |
| `gateway.networking.k8s.io` | `gateways`, `httproutes`, `grpcroutes` | When served |
| `argoproj.io` | `applications`, `applicationsets`, `appprojects` | When served |
| `kustomize.toolkit.fluxcd.io` | `kustomizations` | When served |
| `helm.toolkit.fluxcd.io` | `helmreleases` | When served |
| `pkg.crossplane.io` | `configurations` | When served and `platform_resources.crossplane` is on |
| `apiextensions.crossplane.io` | `compositeresourcedefinitions` | When served and `platform_resources.crossplane` is on |
| `karpenter.sh` | `nodepools` | When served and `platform_resources.karpenter` is on |
| `karpenter.k8s.aws` | `ec2nodeclasses` | When served and `platform_resources.karpenter` is on |
| `grafana.integreatly.org` | `grafanadashboards`, `grafanafolders` | When served and `platform_resources.grafana` is on |

The last rule grants `get` on the non-resource URLs `/api`, `/api/*`, `/apis`,
and `/apis/*`. The collector uses them for API discovery, to learn which
optional families the cluster serves. Kubernetes already allows this for every
authenticated user through the default `system:discovery` role; the rule keeps
the manifest self-contained on clusters that removed that default.

A family the identity may not list is not a failed claim. The collector
records a `forbidden_resource` warning for that family, marks the generation
partial, and commits the rest of the snapshot. A family the cluster does not
serve is skipped silently.

## What it deliberately leaves out

- **Secrets.** No rule names `secrets`, and the collector never calls the
  Secrets API. `kubernetes_live.secret_metadata` facts are inferred from
  Secret names that pods, pod templates, Ingress TLS blocks, ExternalSecret
  targets, and SecretProviderClass `secretObjects` reference. A ProviderConfig
  contributes only the name of the Secret it references.
- **Write and watch verbs.** None are granted or used.

## What `list` still returns to the process

Kubernetes has no names-only list, so a few grants send more bytes to the
collector process than the collector keeps. It discards the extra before
building facts, and none of it reaches a fact, log, or status.

- `configmaps`: the API server sends ConfigMap values. The collector keeps key
  names only. Remove `configmaps` from the rule if the process must not
  receive those bytes; the family then reports a `forbidden_resource`
  warning.
- `secretstores` and `clustersecretstores`: the API server sends the whole
  spec. The collector keeps only each store's name and the one top-level key
  under `spec.provider` (`aws`, `vault`, `gcpsm`, and so on). The collector
  lists them only when an ExternalSecret needs its provider. Without the grant
  the `kubernetes_live.external_secret` facts carry no `provider`.
- `pods` and pod templates in workloads: inline `env` values are part of the
  object. The collector never emits environment variable values.

## Crossplane resources outside a fixed group

Two kinds of Crossplane resource live in groups the installed providers and
XRDs choose, so no static rule can name them:

- **ProviderConfigs** live in each provider's own group, such as
  `aws.upbound.io` or `kubernetes.crossplane.io`.
- **Claims and composite resources** live in the group and under the plural
  names each XRD declares.

[deploy/rbac-crossplane-dynamic.yaml](../../deploy/rbac-crossplane-dynamic.yaml)
adds a second `ClusterRole` and binding for these. It grants `list` on the
resource name `providerconfigs` across all API groups. That is wider than what
the collector reads, because it only looks in provider groups, so narrow
`apiGroups` to your installed providers if you prefer. For Claims and
composites, add one rule per XRD:

```yaml
- apiGroups: ["platform.example.org"]   # the XRD's spec.group
  resources: ["xdatabases", "databases"] # spec.names.plural, spec.claimNames.plural
  verbs: ["list"]
```

The collector refuses to list built-in groups or Secrets even when an XRD
names them. Skip the file entirely if you do not use Crossplane or have set
`platform_resources.crossplane: false`.

Managed resources are a third shape, and they are never listed at all. When
a target sets `platform_resources.crossplane_managed_resources` to an
explicit `<group>/<resource>` allowlist, the collector reads a managed
resource a Composite references with a `GET` by name — deduplicated across
Composites and capped per Composite and per scan — and emits only its
identity, conditions, and `status.atProvider.arn` as a correlation anchor.
Grant `get` on exactly the allowlisted pairs (never `list` or `watch`):

```yaml
- apiGroups: ["iam.aws.upbound.io"]   # the allowlisted group
  resources: ["roles"]                # the allowlisted resource
  verbs: ["get"]
```

The allowlist defaults to empty, which makes zero managed-resource calls. A
`get` left ungranted is a `crossplane_managed_resources` forbidden warning,
not a failed claim.

## Amazon EKS targets

A target with `aws` and `eks` blocks reaches the cluster without a kubeconfig.
The AWS identity the collector runs as needs:

| Permission | Why |
|---|---|
| `eks:DescribeCluster` on the cluster | Read the HTTPS endpoint and CA bundle |
| `sts:AssumeRole` on the target role | Only when `config.aws.assume_role` is set; the role's trust policy must allow the collector's identity and require the configured external ID |

IRSA (IAM Roles for Service Accounts) is the usual way to give the collector pod
its AWS identity. `sts:GetCallerIdentity`, which the collector uses to check the assumed role's
account, needs no IAM permission. Bearer tokens are presigned locally and need
none either.

Kubernetes access is separate from IAM. Map the role to an
[EKS access entry](https://docs.aws.amazon.com/eks/latest/userguide/access-entries.html)
with a Kubernetes group (for example `eshu-kubernetes-live-collector`), then
uncomment the `Group` subject in the `ClusterRoleBinding` in
`deploy/rbac-readonly.yaml`. Do not attach an AWS-managed admin or edit access
policy; the `ClusterRole` here is the whole grant.

An EKS target never falls back to `KUBECONFIG` or in-cluster credentials. A
failed stage (for example `assume_role`, `verify_identity`, or
`describe_cluster`) returns a retryable error and logs the stage as structured
JSON on stderr. See [Deployment — Credentials and least privilege](../deployment.md#credentials-and-least-privilege)
for the config fields.
