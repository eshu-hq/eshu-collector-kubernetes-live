// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package clientgo

import (
	"context"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/eshu-hq/eshu-collector-kubernetes-live/collector"
)

// Gateway API routes. Gateways are lookup input only: each route's resolved
// parent Gateways supply its gateway class (when they agree on one), their
// status addresses, and their listeners' certificateRefs Secret NAMES. A
// Gateway list that is forbidden or absent still lets routes emit, without
// the resolved fields.

// gatewayInfo is the per-Gateway data routes resolve.
type gatewayInfo struct {
	className string
	addresses []string
	tlsNames  []string
}

func (r *optionalRun) collectGatewayRoutes(ctx context.Context) error {
	gateways := map[string]gatewayInfo{}
	err := r.list(ctx, familyGateways, func(_ string, item *unstructured.Unstructured) {
		obj := item.Object
		info := gatewayInfo{className: nestedString(obj, "spec", "gatewayClassName")}
		for _, address := range nestedMaps(obj, "status", "addresses") {
			info.addresses = append(info.addresses, nestedString(address, "value"))
		}
		for _, listener := range nestedMaps(obj, "spec", "listeners") {
			for _, ref := range nestedMaps(listener, "tls", "certificateRefs") {
				kind, group := nestedString(ref, "kind"), nestedString(ref, "group")
				if (kind == "" || kind == "Secret") && (group == "" || group == "core") {
					info.tlsNames = append(info.tlsNames, nestedString(ref, "name"))
				}
			}
		}
		gateways[item.GetNamespace()+"/"+item.GetName()] = info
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

// gatewayRouteObject maps one route. parentRefs and backendRefs carry their
// Gateway API defaults resolved: a parent defaults to group
// gateway.networking.k8s.io, kind Gateway, and the route's namespace; a
// backend to the core group, kind Service, and the route's namespace.
func gatewayRouteObject(meta collector.ObjectMeta, kind string, obj map[string]any, gateways map[string]gatewayInfo) collector.GatewayRouteObject {
	route := collector.GatewayRouteObject{
		Meta:      meta,
		RouteKind: kind,
		Hostnames: nestedStrings(obj, "spec", "hostnames"),
	}
	classNames := map[string]struct{}{}
	for _, parent := range nestedMaps(obj, "spec", "parentRefs") {
		ref := collector.GatewayParentRefSummary{
			Group:       defaultString(nestedString(parent, "group"), gatewayAPIGroup),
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
		route.TLSSecretNames = append(route.TLSSecretNames, info.tlsNames...)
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
			route.BackendRefs = append(route.BackendRefs, collector.GatewayBackendRefSummary{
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

// defaultString returns value, or fallback when value is blank.
func defaultString(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
