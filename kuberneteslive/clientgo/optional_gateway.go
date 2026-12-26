// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive"
)

// Gateway API routes. Gateways are lookup input only: each route's resolved
// parent Gateways supply its gateway class (when they agree on one), their
// status addresses, and their listeners' certificateRefs Secret NAMES (only
// the named listener's when the parentRef sets sectionName). A Gateway list
// that is forbidden or absent still lets routes emit, without the resolved
// fields.

// gatewayInfo is the per-Gateway data routes resolve.
type gatewayInfo struct {
	className string
	addresses []string
	// tlsNames are every listener's certificate Secret names, for a
	// parentRef that attaches to the whole Gateway.
	tlsNames []string
	// tlsByListener are the certificate Secret names per listener name, for
	// a parentRef whose sectionName picks one listener.
	tlsByListener map[string][]string
}

func (r *optionalRun) collectGatewayRoutes(ctx context.Context) error {
	gateways := map[string]gatewayInfo{}
	err := r.list(ctx, familyGateways, func(_ string, item *unstructured.Unstructured) {
		gatewayInto(gateways, item)
	})
	if err != nil {
		return err
	}
	for _, route := range []struct {
		family optionalFamily
		kind   string
	}{{familyHTTPRoutes, "HTTPRoute"}, {familyGRPCRoutes, "GRPCRoute"}} {
		err := r.list(ctx, route.family, func(version string, item *unstructured.Unstructured) {
			meta := unstructuredMeta(route.family.group, version, route.family.resource, item)
			r.out.GatewayRoutes = append(r.out.GatewayRoutes, gatewayRouteObject(meta, route.kind, item.Object, gateways))
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// gatewayInto indexes one Gateway's class, status addresses, and listener
// certificateRefs Secret names under its namespace/name.
func gatewayInto(gateways map[string]gatewayInfo, item *unstructured.Unstructured) {
	obj := item.Object
	info := gatewayInfo{className: nestedString(obj, "spec", "gatewayClassName"), tlsByListener: map[string][]string{}}
	for _, address := range nestedMaps(obj, "status", "addresses") {
		info.addresses = append(info.addresses, nestedString(address, "value"))
	}
	for _, listener := range nestedMaps(obj, "spec", "listeners") {
		listenerName := nestedString(listener, "name")
		for _, ref := range nestedMaps(listener, "tls", "certificateRefs") {
			kind, group := nestedString(ref, "kind"), nestedString(ref, "group")
			if (kind == "" || kind == "Secret") && (group == "" || group == "core") {
				name := nestedString(ref, "name")
				info.tlsNames = append(info.tlsNames, name)
				info.tlsByListener[listenerName] = append(info.tlsByListener[listenerName], name)
			}
		}
	}
	gateways[item.GetNamespace()+"/"+item.GetName()] = info
}

// gatewayRouteObject maps one route. parentRefs and backendRefs carry their
// Gateway API defaults resolved: a parent with no group field defaults to
// group gateway.networking.k8s.io (an explicit "" is the core group, as for a
// GAMMA Service parent, and is kept), kind Gateway, and the route's
// namespace; a backend to the core group, kind Service, and the route's
// namespace.
func gatewayRouteObject(meta kuberneteslive.ObjectMeta, kind string, obj map[string]any, gateways map[string]gatewayInfo) kuberneteslive.GatewayRouteObject {
	route := kuberneteslive.GatewayRouteObject{
		Meta:      meta,
		RouteKind: kind,
		Hostnames: nestedStrings(obj, "spec", "hostnames"),
	}
	classNames := map[string]struct{}{}
	for _, parent := range nestedMaps(obj, "spec", "parentRefs") {
		ref := kuberneteslive.GatewayParentRefSummary{
			Group:       parentGroup(parent),
			Kind:        defaultString(nestedString(parent, "kind"), "Gateway"),
			Namespace:   defaultString(nestedString(parent, "namespace"), meta.Namespace),
			Name:        nestedString(parent, "name"),
			SectionName: nestedString(parent, "sectionName"),
		}
		route.ParentRefs = append(route.ParentRefs, ref)
		if ref.Group != gatewayAPIGroup || ref.Kind != "Gateway" {
			continue
		}
		info, ok := gateways[ref.Namespace+"/"+ref.Name]
		if !ok {
			continue
		}
		if info.className != "" {
			classNames[info.className] = struct{}{}
		}
		route.LoadBalancerIngresses = append(route.LoadBalancerIngresses, info.addresses...)
		if ref.SectionName != "" {
			route.TLSSecretNames = append(route.TLSSecretNames, info.tlsByListener[ref.SectionName]...)
		} else {
			route.TLSSecretNames = append(route.TLSSecretNames, info.tlsNames...)
		}
	}
	if len(classNames) == 1 {
		for name := range classNames {
			route.GatewayClassName = name
		}
	}
	for _, rule := range nestedMaps(obj, "spec", "rules") {
		for _, match := range nestedMaps(rule, "matches") {
			route.Paths = append(route.Paths, nestedString(match, "path", "value"))
		}
		for _, backend := range nestedMaps(rule, "backendRefs") {
			route.BackendRefs = append(route.BackendRefs, kuberneteslive.GatewayBackendRefSummary{
				Group:     nestedString(backend, "group"),
				Kind:      defaultString(nestedString(backend, "kind"), "Service"),
				Namespace: defaultString(nestedString(backend, "namespace"), meta.Namespace),
				Name:      nestedString(backend, "name"),
				Port:      nestedInt32(backend, "port"),
				Weight:    nestedInt32(backend, "weight"),
			})
		}
	}
	return route
}

// parentGroup returns a parentRef's group: gateway.networking.k8s.io when the
// field is absent or not a string, and the written value otherwise, so an
// explicit "" (the core group) is not rewritten to the Gateway API group.
func parentGroup(parent map[string]any) string {
	group, found, err := unstructured.NestedString(parent, "group")
	if !found || err != nil {
		return gatewayAPIGroup
	}
	return group
}

// defaultString returns value, or fallback when value is blank.
func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
