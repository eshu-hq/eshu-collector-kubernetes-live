// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import "testing"

// TestSanitizeURLDropsOpaqueAuthorityCredentials pins the shared SDK
// urlredact.CarriesUserinfo check sanitizeURL relies on for non-hierarchical
// values: an authority-shaped opaque body that carries userinfo is dropped,
// while plain references pass through unchanged.
func TestSanitizeURLDropsOpaqueAuthorityCredentials(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		value string
		want  string
	}{
		{"opaque userinfo", "svc:PASSWORD@h.internal:5432/tool", ""},
		{"scheme-less userinfo reading", "user:secret@host/repo", ""},
		{"plain opaque reference", "oci:registry.example/chart", "oci:registry.example/chart"},
		{"package reference with at", "npm/lodash@4.17", "npm/lodash@4.17"},
		{"unparseable value fails closed", "http://example.com/\x7f", ""},
	}
	for _, tc := range cases {
		if got := sanitizeURL(tc.value); got != tc.want {
			t.Errorf("%s: sanitizeURL(%q) = %q, want %q", tc.name, tc.value, got, tc.want)
		}
	}
}
