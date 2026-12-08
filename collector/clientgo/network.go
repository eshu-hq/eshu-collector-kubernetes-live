// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/collector"
)

// ListServices and ListIngresses moved here from adapter.go (#39) when the
// Service and Ingress object facts added their spec and status mapping.

// ListServices lists services across all namespaces. It maps the declared
// type, cluster IP, external name, ports, selector, load-balancer ingress
// hostnames/IPs, and allowlisted annotations (collector.FilterServiceAnnotations).
func (a *Adapter) ListServices(ctx context.Context) (collector.ListResult[collector.ServiceObject], error) {
	var items []collector.ServiceObject
	partial, reason, err := a.paginate(ctx, func(opts metav1.ListOptions) (string, error) {
		list, err := a.clientset.CoreV1().Services(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, serviceObject(&list.Items[i]))
		}
		return list.Continue, nil
	})
	if err != nil {
		return collector.ListResult[collector.ServiceObject]{}, err
	}
	return collector.ListResult[collector.ServiceObject]{Items: items, Partial: partial, Reason: reason}, nil
}

// ListIngresses lists ingresses across all namespaces.
func (a *Adapter) ListIngresses(ctx context.Context) (collector.ListResult[collector.IngressObject], error) {
	var items []collector.IngressObject
	partial, reason, err := a.paginate(ctx, func(opts metav1.ListOptions) (string, error) {
		list, err := a.clientset.NetworkingV1().Ingresses(metav1.NamespaceAll).List(ctx, opts)
		if err != nil {
			return "", err
		}
		for i := range list.Items {
			items = append(items, ingressObject(&list.Items[i]))
		}
		return list.Continue, nil
	})
	if err != nil {
		return collector.ListResult[collector.IngressObject]{}, err
	}
	return collector.ListResult[collector.IngressObject]{Items: items, Partial: partial, Reason: reason}, nil
}

func serviceObject(svc *corev1.Service) collector.ServiceObject {
	ports := make([]collector.ServicePortSummary, 0, len(svc.Spec.Ports))
	for _, port := range svc.Spec.Ports {
		ports = append(ports, collector.ServicePortSummary{
			Name:       port.Name,
			Protocol:   string(port.Protocol),
			Port:       port.Port,
			TargetPort: intOrString(&port.TargetPort),
			NodePort:   port.NodePort,
		})
	}
	return collector.ServiceObject{
		Meta:                  objectMeta("", "v1", "services", svc.ObjectMeta),
		Selector:              copyStringMap(svc.Spec.Selector),
		Type:                  string(svc.Spec.Type),
		ClusterIP:             svc.Spec.ClusterIP,
		ExternalName:          svc.Spec.ExternalName,
		Ports:                 ports,
		LoadBalancerIngresses: loadBalancerIngresses(svc.Status.LoadBalancer.Ingress),
		Annotations:           collector.FilterServiceAnnotations(svc.Annotations),
	}
}

func ingressObject(ing *networkingv1.Ingress) collector.IngressObject {
	// A nil or whitespace-only spec.ingressClassName falls back to the legacy
	// kubernetes.io/ingress.class annotation.
	class := ""
	if ing.Spec.IngressClassName != nil {
		class = strings.TrimSpace(*ing.Spec.IngressClassName)
	}
	if class == "" {
		class = strings.TrimSpace(ing.Annotations["kubernetes.io/ingress.class"])
	}
	var hostnames, tlsSecrets []string
	var paths []collector.IngressPathSummary
	for ri := range ing.Spec.Rules {
		rule := &ing.Spec.Rules[ri]
		hostnames = append(hostnames, rule.Host)
		if rule.HTTP == nil {
			continue
		}
		for pi := range rule.HTTP.Paths {
			path := &rule.HTTP.Paths[pi]
			summary := collector.IngressPathSummary{Host: rule.Host, Path: path.Path}
			if path.PathType != nil {
				summary.PathType = string(*path.PathType)
			}
			if svc := path.Backend.Service; svc != nil {
				summary.BackendService = svc.Name
				summary.BackendPort = serviceBackendPort(svc.Port)
			}
			paths = append(paths, summary)
		}
	}
	for _, tls := range ing.Spec.TLS {
		hostnames = append(hostnames, tls.Hosts...)
		// The Secret NAME only: the TLS Secret itself is never read.
		tlsSecrets = append(tlsSecrets, tls.SecretName)
	}
	var lb []string
	for _, entry := range ing.Status.LoadBalancer.Ingress {
		lb = append(lb, firstNonEmpty(entry.Hostname, entry.IP))
	}
	return collector.IngressObject{
		Meta:                  objectMeta("networking.k8s.io", "v1", "ingresses", ing.ObjectMeta),
		BackendServices:       ingressBackendServices(ing),
		IngressClass:          class,
		Hostnames:             hostnames,
		Paths:                 paths,
		LoadBalancerIngresses: lb,
		TLSSecretNames:        tlsSecrets,
		Annotations:           collector.FilterIngressAnnotations(ing.Annotations),
	}
}

// serviceBackendPort renders an Ingress backend port as its number or name.
func serviceBackendPort(port networkingv1.ServiceBackendPort) string {
	if port.Name != "" {
		return port.Name
	}
	if port.Number != 0 {
		return strconv.Itoa(int(port.Number))
	}
	return ""
}

// intOrString renders an IntOrString as its name or number, or "" when it is
// nil or the zero integer (Kubernetes' "unset").
func intOrString(value *intstr.IntOrString) string {
	if value == nil {
		return ""
	}
	if value.Type == intstr.String {
		return value.StrVal
	}
	if value.IntVal == 0 {
		return ""
	}
	return strconv.Itoa(int(value.IntVal))
}

// loadBalancerIngresses returns each Service load-balancer entry's hostname,
// else its IP.
func loadBalancerIngresses(entries []corev1.LoadBalancerIngress) []string {
	var out []string
	for _, entry := range entries {
		out = append(out, firstNonEmpty(entry.Hostname, entry.IP))
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func ingressBackendServices(ing *networkingv1.Ingress) []string {
	seen := make(map[string]struct{})
	var services []string
	add := func(backend *networkingv1.IngressBackend) {
		if backend == nil || backend.Service == nil {
			return
		}
		name := backend.Service.Name
		if name == "" {
			return
		}
		if _, ok := seen[name]; ok {
			return
		}
		seen[name] = struct{}{}
		services = append(services, name)
	}
	add(ing.Spec.DefaultBackend)
	for ri := range ing.Spec.Rules {
		rule := &ing.Spec.Rules[ri]
		if rule.HTTP == nil {
			continue
		}
		for pi := range rule.HTTP.Paths {
			add(&rule.HTTP.Paths[pi].Backend)
		}
	}
	return services
}
