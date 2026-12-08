// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	sdkcollector "github.com/eshu-hq/eshu-sdk/collector"
	sdkfactschema "github.com/eshu-hq/eshu-sdk/factschema"
	kuberneteslivev1 "github.com/eshu-hq/eshu-sdk/factschema/kuberneteslive/v1"
)

// Fact kinds and schema versions added by eshu-hq/eshu-collector-kubernetes-live#39.
// Each value is the published factschema wire kind.
const (
	KubernetesServiceFactKind               = sdkfactschema.FactKindKubernetesLiveService
	KubernetesIngressFactKind               = sdkfactschema.FactKindKubernetesLiveIngress
	KubernetesNodeFactKind                  = sdkfactschema.FactKindKubernetesLiveNode
	KubernetesPersistentVolumeClaimFactKind = sdkfactschema.FactKindKubernetesLivePersistentVolumeClaim
	KubernetesPersistentVolumeFactKind      = sdkfactschema.FactKindKubernetesLivePersistentVolume
	KubernetesConfigMapMetadataFactKind     = sdkfactschema.FactKindKubernetesLiveConfigMapMetadata
	KubernetesSecretMetadataFactKind        = sdkfactschema.FactKindKubernetesLiveSecretMetadata
	KubernetesNetworkPolicyFactKind         = sdkfactschema.FactKindKubernetesLiveNetworkPolicy
	KubernetesHPAFactKind                   = sdkfactschema.FactKindKubernetesLiveHPA
	KubernetesPDBFactKind                   = sdkfactschema.FactKindKubernetesLivePDB

	// KubernetesObjectSchemaVersion is the schema version of every #39 object
	// fact kind.
	KubernetesObjectSchemaVersion = "1.0.0"
)

// ObjectFactContext carries the snapshot boundary fields every object fact
// shares: the cluster, the generation, the collector instance, the fencing
// token, the observation time, and the operator source URI.
type ObjectFactContext struct {
	ClusterID           string
	GenerationID        string
	CollectorInstanceID string
	FencingToken        int64
	ObservedAt          time.Time
	SourceURI           string
}

// objectBase is the identity block every object fact payload starts with.
type objectBase struct {
	objectID  string
	clusterID *string
	namespace *string
	name      *string
	uid       *string
	gvr       *string
}

// objectEnvelope validates the identity and boundary, lets encode build the
// kind's payload from the identity block, and wraps it in an envelope keyed on
// the object ID.
func (fc ObjectFactContext) objectEnvelope(
	meta ObjectMeta,
	kind string,
	encode func(objectBase) (map[string]any, error),
) (Envelope, error) {
	identity := identityFromMeta(fc.ClusterID, meta)
	if err := identity.Validate(); err != nil {
		return Envelope{}, fmt.Errorf("%s identity: %w", kind, err)
	}
	if err := validateBoundary(fc.GenerationID, fc.CollectorInstanceID, kind+" observation"); err != nil {
		return Envelope{}, err
	}
	gvr := identity.GroupVersionResource()
	base := objectBase{
		objectID:  identity.ObjectID(),
		clusterID: optionalString(identity.ClusterID),
		namespace: optionalString(identity.Namespace),
		name:      optionalString(identity.Name),
		uid:       optionalString(identity.UID),
		gvr:       &gvr,
	}
	payload, err := encode(base)
	if err != nil {
		return Envelope{}, fmt.Errorf("encode %s payload: %w", kind, err)
	}
	return fc.wrap(identity.ClusterID, kind, base.objectID, payload)
}

// wrap stamps the collector instance and builds the envelope keyed on key.
func (fc ObjectFactContext) wrap(clusterID, kind, key string, payload map[string]any) (Envelope, error) {
	payload["collector_instance_id"] = fc.CollectorInstanceID
	return newEnvelope(clusterID, kind, KubernetesObjectSchemaVersion, key, fc.GenerationID,
		fc.CollectorInstanceID, fc.FencingToken, fc.ObservedAt, fc.SourceURI, key, payload)
}

// anchors returns the object ID followed by the sorted, deduplicated extras.
func anchors(objectID string, extras ...string) []string {
	return append([]string{objectID}, sortedUniqueStrings(extras)...)
}

// NewServiceEnvelope builds the kubernetes_live.service fact for one Service.
func NewServiceEnvelope(fc ObjectFactContext, service ServiceObject) (Envelope, error) {
	return fc.objectEnvelope(service.Meta, KubernetesServiceFactKind, func(base objectBase) (map[string]any, error) {
		lb := sortedUniqueStrings(service.LoadBalancerIngresses)
		ports := make([]kuberneteslivev1.ServicePort, 0, len(service.Ports))
		for _, port := range service.Ports {
			ports = append(ports, kuberneteslivev1.ServicePort{
				Name:       optionalString(port.Name),
				Protocol:   optionalString(port.Protocol),
				Port:       nonZeroInt32(port.Port),
				TargetPort: optionalString(port.TargetPort),
				NodePort:   nonZeroInt32(port.NodePort),
			})
		}
		if len(ports) == 0 {
			ports = nil
		}
		return sdkfactschema.EncodeKubernetesLiveService(kuberneteslivev1.Service{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			Type:                  optionalString(service.Type),
			ClusterIP:             optionalString(service.ClusterIP),
			ExternalName:          optionalString(service.ExternalName),
			Ports:                 ports,
			Selector:              sortedStringMap(service.Selector),
			LoadBalancerIngresses: lb,
			Labels:                sortedStringMap(service.Meta.Labels),
			Annotations:           FilterServiceAnnotations(service.Annotations),
			CorrelationAnchors:    anchors(base.objectID, slices.Concat(lb, []string{service.ExternalName})...),
		})
	})
}

// NewIngressEnvelope builds the kubernetes_live.ingress fact for one Ingress.
func NewIngressEnvelope(fc ObjectFactContext, ingress IngressObject) (Envelope, error) {
	return fc.objectEnvelope(ingress.Meta, KubernetesIngressFactKind, func(base objectBase) (map[string]any, error) {
		hostnames := sortedUniqueStrings(ingress.Hostnames)
		lb := sortedUniqueStrings(ingress.LoadBalancerIngresses)
		return sdkfactschema.EncodeKubernetesLiveIngress(kuberneteslivev1.Ingress{
			ObjectID: base.objectID, ClusterID: base.clusterID, Namespace: base.namespace,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			IngressClass:          optionalString(ingress.IngressClass),
			Hostnames:             hostnames,
			Paths:                 ingressPaths(ingress.Paths),
			LoadBalancerIngresses: lb,
			TLSSecretNames:        sortedUniqueStrings(ingress.TLSSecretNames),
			Labels:                sortedStringMap(ingress.Meta.Labels),
			Annotations:           FilterIngressAnnotations(ingress.Annotations),
			CorrelationAnchors:    anchors(base.objectID, slices.Concat(hostnames, lb)...),
		})
	})
}

// ingressPaths maps paths in a deterministic (host, path, type, backend)
// order so the payload bytes do not depend on rule declaration order.
func ingressPaths(paths []IngressPathSummary) []kuberneteslivev1.IngressPath {
	if len(paths) == 0 {
		return nil
	}
	sorted := append([]IngressPathSummary(nil), paths...)
	sort.SliceStable(sorted, func(i, j int) bool {
		a, b := sorted[i], sorted[j]
		return strings.Join([]string{a.Host, a.Path, a.PathType, a.BackendService, a.BackendPort}, "\x00") <
			strings.Join([]string{b.Host, b.Path, b.PathType, b.BackendService, b.BackendPort}, "\x00")
	})
	out := make([]kuberneteslivev1.IngressPath, 0, len(sorted))
	for _, path := range sorted {
		out = append(out, kuberneteslivev1.IngressPath{
			Host:           optionalString(path.Host),
			Path:           optionalString(path.Path),
			PathType:       optionalString(path.PathType),
			BackendService: optionalString(path.BackendService),
			BackendPort:    optionalString(path.BackendPort),
		})
	}
	return out
}

// Node topology labels, in lookup-precedence order.
var (
	nodeInstanceTypeLabels = []string{"node.kubernetes.io/instance-type", "beta.kubernetes.io/instance-type"}
	nodeZoneLabels         = []string{"topology.kubernetes.io/zone"}
	nodeRegionLabels       = []string{"topology.kubernetes.io/region"}
	nodeGroupLabels        = []string{"eks.amazonaws.com/nodegroup", "karpenter.sh/nodepool", "cloud.google.com/gke-nodepool"}
)

// NewNodeEnvelope builds the kubernetes_live.node fact for one Node.
func NewNodeEnvelope(fc ObjectFactContext, node NodeObject) (Envelope, error) {
	return fc.objectEnvelope(node.Meta, KubernetesNodeFactKind, func(base objectBase) (map[string]any, error) {
		unschedulable := node.Unschedulable
		return sdkfactschema.EncodeKubernetesLiveNode(kuberneteslivev1.Node{
			ObjectID: base.objectID, ClusterID: base.clusterID,
			Name: base.name, UID: base.uid, GroupVersionResource: base.gvr,
			ProviderID:         optionalString(node.ProviderID),
			InstanceType:       firstLabel(node.Meta.Labels, nodeInstanceTypeLabels),
			Zone:               firstLabel(node.Meta.Labels, nodeZoneLabels),
			Region:             firstLabel(node.Meta.Labels, nodeRegionLabels),
			Nodegroup:          firstLabel(node.Meta.Labels, nodeGroupLabels),
			KubeletVersion:     optionalString(node.KubeletVersion),
			Ready:              nodeReady(node.Conditions),
			Unschedulable:      &unschedulable,
			Conditions:         conditionSummaries(node.Conditions),
			Labels:             sortedStringMap(node.Meta.Labels),
			CorrelationAnchors: anchors(base.objectID, node.ProviderID),
		})
	})
}

// firstLabel returns the first non-blank value among keys, or nil.
func firstLabel(labels map[string]string, keys []string) *string {
	for _, key := range keys {
		if value := optionalString(labels[key]); value != nil {
			return value
		}
	}
	return nil
}

// nodeReady reports the Ready condition: true only for status "True", false
// for any other reported status, nil when the node reports no Ready condition.
func nodeReady(conditions []ConditionSummary) *bool {
	for _, condition := range conditions {
		if strings.TrimSpace(condition.Type) == "Ready" {
			ready := strings.TrimSpace(condition.Status) == "True"
			return &ready
		}
	}
	return nil
}

// conditionSummaries maps conditions sorted by type; nil when there are none.
func conditionSummaries(conditions []ConditionSummary) []kuberneteslivev1.ObjectConditionSummary {
	if len(conditions) == 0 {
		return nil
	}
	sorted := append([]ConditionSummary(nil), conditions...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Type < sorted[j].Type })
	out := make([]kuberneteslivev1.ObjectConditionSummary, 0, len(sorted))
	for _, condition := range sorted {
		out = append(out, kuberneteslivev1.ObjectConditionSummary{
			Type:   optionalString(condition.Type),
			Status: optionalString(condition.Status),
			Reason: optionalString(condition.Reason),
		})
	}
	return out
}

// nonZeroInt32 returns nil for zero, a pointer to value otherwise. Kubernetes
// uses zero for "unset" on Service port and nodePort fields.
func nonZeroInt32(value int32) *int32 {
	if value == 0 {
		return nil
	}
	return &value
}

// annotationAllowlist is a fixed set of exact annotation keys. There is
// deliberately no prefix matching: controller annotation namespaces mix
// routing metadata with credentials (alb.ingress.kubernetes.io/auth-idp-oidc
// carries a JSON clientSecret), so every emitted key is named individually.
type annotationAllowlist map[string]struct{}

func newAnnotationAllowlist(keys ...string) annotationAllowlist {
	out := make(annotationAllowlist, len(keys))
	for _, key := range keys {
		out[key] = struct{}{}
	}
	return out
}

// sharedAnnotationKeys are the DNS, GitOps tracking, and recommended app
// labels-as-annotations both Services and Ingresses may carry.
var sharedAnnotationKeys = []string{
	"external-dns.alpha.kubernetes.io/hostname",
	"argocd.argoproj.io/tracking-id",
	"app.kubernetes.io/name",
	"app.kubernetes.io/instance",
	"app.kubernetes.io/part-of",
	"app.kubernetes.io/version",
}

var serviceAnnotationAllowlist = newAnnotationAllowlist(append([]string{
	"service.beta.kubernetes.io/aws-load-balancer-type",
	"service.beta.kubernetes.io/aws-load-balancer-scheme",
	"service.beta.kubernetes.io/aws-load-balancer-nlb-target-type",
	"service.beta.kubernetes.io/aws-load-balancer-internal",
	"service.beta.kubernetes.io/aws-load-balancer-name",
	"service.beta.kubernetes.io/aws-load-balancer-ssl-cert",
	"service.beta.kubernetes.io/aws-load-balancer-ssl-ports",
	"service.beta.kubernetes.io/aws-load-balancer-backend-protocol",
	"service.beta.kubernetes.io/aws-load-balancer-cross-zone-load-balancing-enabled",
	"service.beta.kubernetes.io/aws-load-balancer-subnets",
}, sharedAnnotationKeys...)...)

var ingressAnnotationAllowlist = newAnnotationAllowlist(append([]string{
	"kubernetes.io/ingress.class",
	"cert-manager.io/cluster-issuer",
	"cert-manager.io/issuer",
	"alb.ingress.kubernetes.io/scheme",
	"alb.ingress.kubernetes.io/target-type",
	"alb.ingress.kubernetes.io/load-balancer-name",
	"alb.ingress.kubernetes.io/group.name",
	"alb.ingress.kubernetes.io/group.order",
	"alb.ingress.kubernetes.io/listen-ports",
	"alb.ingress.kubernetes.io/certificate-arn",
	"alb.ingress.kubernetes.io/ssl-policy",
	"alb.ingress.kubernetes.io/backend-protocol",
	"alb.ingress.kubernetes.io/subnets",
	"alb.ingress.kubernetes.io/security-groups",
	"alb.ingress.kubernetes.io/healthcheck-path",
	"alb.ingress.kubernetes.io/load-balancer-attributes",
	"alb.ingress.kubernetes.io/tags",
}, sharedAnnotationKeys...)...)

// FilterServiceAnnotations restricts a Service's annotations to an exact-key
// allowlist of AWS load balancer, external-dns, ArgoCD tracking, and
// app.kubernetes.io routing metadata. Annotation values are unbounded
// (last-applied-configuration can embed a whole manifest), so nothing outside
// the allowlist may reach a fact.
func FilterServiceAnnotations(input map[string]string) map[string]string {
	return serviceAnnotationAllowlist.filter(input)
}

// FilterIngressAnnotations restricts an Ingress's annotations to an exact-key
// allowlist of ALB controller routing and load balancer settings, ingress
// class, external-dns, cert-manager issuer, ArgoCD tracking, and
// app.kubernetes.io keys. ALB auth annotations (auth-idp-oidc,
// auth-idp-cognito) are never collected.
func FilterIngressAnnotations(input map[string]string) map[string]string {
	return ingressAnnotationAllowlist.filter(input)
}

// filter returns the allowlisted subset, or nil when none matches. A key the
// SDK classifies as sensitive-shaped is dropped even when allowlisted: the
// result validator rejects such a key anywhere in a payload, which would fail
// the whole cluster snapshot.
func (a annotationAllowlist) filter(input map[string]string) map[string]string {
	var out map[string]string
	for key, value := range input {
		key = strings.TrimSpace(key)
		if _, ok := a[key]; !ok || sdkcollector.IsSensitiveKeyName(key) {
			continue
		}
		if out == nil {
			out = make(map[string]string)
		}
		out[key] = value
	}
	return out
}
