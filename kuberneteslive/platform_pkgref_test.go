// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package kuberneteslive

import (
	"strings"
	"testing"
)

// TestSanitizePackageRefNeverKeepsACredential covers the package reference
// shapes that carry a credential without a literal "://": the same families
// that once slipped past redact.RepoURL for Flux chart references.
func TestSanitizePackageRefNeverKeepsACredential(t *testing.T) {
	t.Parallel()

	digest := "sha256:" + strings.Repeat("a", 64)
	leaks := []string{
		platformCanary + "%40xpkg.upbound.io/acme/pkg:v1",
		"https:/bot:" + platformCanary + "%40registry.example.test/acme/pkg:v1",
		"xpkg.upbound.io/acme/pkg:v1?token=" + platformCanary,
		"xpkg.upbound.io/acme/pkg:v1;jsessionid=" + platformCanary,
		"xpkg.upbound.io/acme/pkg@" + digest + "?token=" + platformCanary,
		"bot:" + platformCanary + "@xpkg.upbound.io/acme/pkg:v1",
		platformCanary + "@xpkg.upbound.io/acme/pkg:v1",
		"https://bot:" + platformCanary + "@registry.example.test/acme/pkg:v1",
		"xpkg.upbound.io/acme/pkg@sha256:" + platformCanary,
		"xpkg.upbound.io/acme/pkg#" + platformCanary + "@x",
	}
	for _, ref := range leaks {
		if got := sanitizePackageRef(ref); strings.Contains(got, platformCanary) {
			t.Errorf("sanitizePackageRef(%q) = %q, still carries the credential", ref, got)
		}
	}
	keeps := map[string]string{
		"xpkg.upbound.io/acme/pkg:v1.2.0":                    "xpkg.upbound.io/acme/pkg:v1.2.0",
		"xpkg.upbound.io/acme/pkg@" + digest:                 "xpkg.upbound.io/acme/pkg@" + digest,
		"xpkg.upbound.io/acme/pkg:v1@" + digest:              "xpkg.upbound.io/acme/pkg:v1@" + digest,
		"registry.example.test:5000/acme/pkg:v1":             "registry.example.test:5000/acme/pkg:v1",
		"oci://registry.example.test/acme/pkg:v1":            "oci://registry.example.test/acme/pkg:v1",
		"  xpkg.upbound.io/acme/pkg:v1  ":                    "xpkg.upbound.io/acme/pkg:v1",
		"https://bot:x@registry.example.test/pkg:v1?token=y": "https://registry.example.test/pkg:v1",
	}
	for ref, want := range keeps {
		if got := sanitizePackageRef(ref); got != want {
			t.Errorf("sanitizePackageRef(%q) = %q, want %q", ref, got, want)
		}
	}
	if got := sanitizePackageRef("xpkg.upbound.io/acme/pkg@sha256:" + strings.Repeat("A", 64)); got != "" {
		t.Errorf("uppercase digest = %q, want dropped", got)
	}
	if got := sanitizePackageRef("xpkg.upbound.io/acme/pkg@sha256:abc"); got != "" {
		t.Errorf("short digest = %q, want dropped", got)
	}
}
