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
