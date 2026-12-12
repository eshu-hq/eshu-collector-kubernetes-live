// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"strings"
	"testing"
)

func platformConfig(block any) map[string]any {
	config := validLiveTargetConfig()
	config["platform_resources"] = block
	return config
}

// TestResolveTargetPlatformFamiliesDefaultOn proves an activation without the
// platform_resources block, or with every family on, disables nothing.
func TestResolveTargetPlatformFamiliesDefaultOn(t *testing.T) {
	t.Parallel()

	for name, config := range map[string]map[string]any{
		"no block":     validLiveTargetConfig(),
		"empty block":  platformConfig(map[string]any{}),
		"explicit on":  platformConfig(map[string]any{"argocd": true, "crossplane": true, "karpenter": true, "grafana": true}),
		"null members": platformConfig(map[string]any{"argocd": nil}),
	} {
		target, _, err := resolveTarget(config, liveScopeID(t))
		if err != nil {
			t.Fatalf("%s: resolveTarget() error = %v", name, err)
		}
		if len(target.DisabledPlatformFamilies) != 0 {
			t.Errorf("%s: disabled = %v, want none", name, target.DisabledPlatformFamilies)
		}
	}
}

func TestResolveTargetPlatformFamiliesCanBeSwitchedOff(t *testing.T) {
	t.Parallel()

	target, _, err := resolveTarget(platformConfig(map[string]any{"grafana": false, "argocd": false, "karpenter": true}), liveScopeID(t))
	if err != nil {
		t.Fatalf("resolveTarget() error = %v", err)
	}
	if got := strings.Join(target.DisabledPlatformFamilies, ","); got != "argocd,grafana" {
		t.Fatalf("disabled = %q, want argocd,grafana in sorted order", got)
	}
}

// TestResolveTargetPlatformFamiliesFailClosed proves an unknown family or a
// non-boolean value is rejected without echoing the key or value.
func TestResolveTargetPlatformFamiliesFailClosed(t *testing.T) {
	t.Parallel()

	for name, block := range map[string]any{
		"unknown family": map[string]any{"flux": false},
		"string value":   map[string]any{"argocd": "SECRET"},
		"not an object":  "SECRET",
		"list":           []any{"argocd"},
	} {
		_, _, err := resolveTarget(platformConfig(block), liveScopeID(t))
		if err == nil {
			t.Errorf("%s: resolveTarget() error = nil, want rejection", name)
			continue
		}
		if strings.Contains(err.Error(), "SECRET") || strings.Contains(err.Error(), "flux") {
			t.Errorf("%s: rejection echoes the key or value: %v", name, err)
		}
	}
}
