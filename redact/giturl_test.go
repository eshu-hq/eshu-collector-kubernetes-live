// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package redact

import (
	"strings"
	"testing"
)

func TestRepoURLStripsCredentialsQueryAndFragment(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, in, want string
	}{
		{"https userinfo token and private_token query", "https://bot:CANARY_TOKEN@github.com/org/repo.git?private_token=CANARY_QUERY", "https://github.com/org/repo.git"},
		{"https user only", "https://deploy@gitlab.example.com/group/app", "https://gitlab.example.com/group/app"},
		{"access_token and fragment", "https://github.com/org/repo?access_token=CANARY_QUERY#CANARY_FRAG", "https://github.com/org/repo"},
		{"force query", "https://github.com/org/repo?", "https://github.com/org/repo"},
		{"ssh user and password", "ssh://user:CANARY_PASS@git.example.com:2222/org/repo.git", "ssh://git.example.com:2222/org/repo.git"},
		{"scp style", "git@github.com:org/repo.git", "github.com:org/repo.git"},
		{"scp style with password-like user", "bot:CANARY_PASS@github.com:org/repo.git", "github.com:org/repo.git"},
		{"scp style query", "git@github.com:org/repo.git?token=CANARY_QUERY", "github.com:org/repo.git"},
		{"oci helm repo", "oci://ghcr.io/org/charts", "oci://ghcr.io/org/charts"},
		{"plain https", "https://charts.example.com", "https://charts.example.com"},
		{"kubernetes api server", "https://kubernetes.default.svc", "https://kubernetes.default.svc"},
		{"blank", "   ", ""},
		{"unparseable", "https://exa mple.com/%zz", ""},
		{"opaque credential", "svc:CANARY_PASS@host.internal/tool", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := RepoURL(tc.in)
			if got != tc.want {
				t.Fatalf("RepoURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
			for _, canary := range []string{"CANARY", "private_token", "access_token"} {
				if strings.Contains(got, canary) {
					t.Fatalf("RepoURL(%q) = %q leaks %q", tc.in, got, canary)
				}
			}
		})
	}
}

// TestRepoURLFailsClosedOnCredentialBypasses pins the shapes that once
// slipped a token past RepoURL: a single-slash scheme typo, an scp-style
// password containing "/", a schemeless PAT-as-username, a numeric "port"
// that pushes the real userinfo into the path, and matrix parameters.
func TestRepoURLFailsClosedOnCredentialBypasses(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name, in, want string
	}{
		{"single-slash scheme typo", "https:/bot:CANARY_TOKEN@github.com/org/repo.git", ""},
		{"scp password with slash", "bot:abc/CANARY_TOKEN@github.com:org/repo.git", ""},
		{"schemeless PAT as username", "CANARY_TOKEN@github.com/org/repo.git", ""},
		{"numeric port pushes userinfo into path", "https://bot:12345/CANARY_TOKEN@github.com/org/repo.git", ""},
		{"invalid port pushes userinfo into path", "https://user:a/CANARY_TOKEN@host/repo", ""},
		{"scp path carrying a scheme", "github.com:https://CANARY_TOKEN@evil/x", ""},
		{"scp path carrying an at sign", "git@github.com:org/CANARY_TOKEN@repo.git", ""},
		{"semicolon in host", "https://github.com;token=CANARY_TOKEN/org/repo.git", ""},
		{"jsessionid matrix param", "https://github.com/org/repo.git;jsessionid=CANARY_TOKEN", "https://github.com/org/repo.git"},
		{"token matrix param mid path", "https://github.com/org;token=CANARY_TOKEN/repo.git", "https://github.com/org"},
		{"scp matrix param", "git@github.com:org/repo.git;token=CANARY_TOKEN", "github.com:org/repo.git"},
		{"http userinfo", "http://bot:CANARY_TOKEN@git.example.test/org/repo.git", "http://git.example.test/org/repo.git"},
		{"git protocol userinfo", "git://bot:CANARY_TOKEN@git.example.test/org/repo.git", "git://git.example.test/org/repo.git"},
		{"ipv6 host userinfo", "https://bot:CANARY_TOKEN@[2001:db8::1]:8443/org/repo.git", "https://[2001:db8::1]:8443/org/repo.git"},
		{"ipv6 scp form", "git@[2001:db8::1]:org/repo.git", ""},
		{"encoded single-slash scheme typo", "https:/bot:CANARY_TOKEN%40github.com/org/repo.git", ""},
		{"encoded scp password with slash", "bot:abc/CANARY_TOKEN%40github.com:org/repo.git", ""},
		{"encoded schemeless PAT", "CANARY_TOKEN%40github.com/org/repo.git", ""},
		{"encoded numeric port path userinfo", "https://bot:12345/CANARY_TOKEN%40github.com/org/repo.git", ""},
		{"encoded at in host", "https://CANARY_TOKEN%40github.com/org/repo.git", ""},
		{"bad escape in schemeless value", "CANARY_TOKEN%zz/org", ""},
		{"query hides at in host", "https://CANARY_TOKEN?x@github.com/org/repo.git", ""},
		{"query hides at in host encoded", "https://CANARY_TOKEN?x%40github.com/org/repo.git", ""},
		{"fragment hides at in host", "https://CANARY_TOKEN#x@github.com/org/repo.git", ""},
		{"fragment hides at in host encoded", "https://CANARY_TOKEN#x%40github.com/org/repo.git", ""},
		{"port path matrix hides at", "https://bot:12345/CANARY_TOKEN;x@github.com/org/repo.git", ""},
		{"port path matrix hides at encoded", "https://bot:12345/CANARY_TOKEN;x%40github.com/org/repo.git", ""},
		{"scheme typo query hides at", "https:/bot:CANARY_TOKEN?x@github.com/org/repo.git", ""},
		{"scheme typo query hides at encoded", "https:/bot:CANARY_TOKEN?x%40github.com/org/repo.git", ""},
		{"schemeless query hides at", "CANARY_TOKEN?x@github.com/org/repo.git", ""},
		{"schemeless query hides at encoded", "CANARY_TOKEN?x%40github.com/org/repo.git", ""},
		{"schemeless matrix hides at", "CANARY_TOKEN;x@github.com/org/repo.git", ""},
		{"schemeless matrix hides at encoded", "CANARY_TOKEN;x%40github.com/org/repo.git", ""},
		{"scp password query hides at", "bot:abc/CANARY_TOKEN?x@github.com:org/repo.git", ""},
		{"scp password query hides at encoded", "bot:abc/CANARY_TOKEN?x%40github.com:org/repo.git", ""},
		{"scp path matrix hides at", "git@bot:CANARY_TOKEN/x;y@github.com:org/repo.git", ""},
		{"scp path matrix hides at encoded", "git@bot:CANARY_TOKEN/x;y%40github.com:org/repo.git", ""},
		{"plain relative path", "deploy/checkout", "deploy/checkout"},
		{"bare chart name", "redis", "redis"},
		{"chart repo path", "charts/redis", "charts/redis"},
		{"relative chart path", "./charts/redis", "./charts/redis"},
		{"templated chart", "{{.chart}}", "{{.chart}}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := RepoURL(tc.in)
			if got != tc.want {
				t.Fatalf("RepoURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if strings.Contains(got, "CANARY") {
				t.Fatalf("RepoURL(%q) = %q leaks the canary", tc.in, got)
			}
		})
	}
}

func TestHasSchemePrefix(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]bool{
		"https:/evil/x":   true,
		"git+ssh://h/x":   true,
		"s3:/bucket":      true,
		"org/repo.git":    false,
		":/x":             false,
		"1abc:/x":         false,
		"ab_c:/x":         false,
		"org/repo:/x":     false,
		"no-colon-at-all": false,
	} {
		if got := hasSchemePrefix(in); got != want {
			t.Errorf("hasSchemePrefix(%q) = %v, want %v", in, got, want)
		}
	}
}
