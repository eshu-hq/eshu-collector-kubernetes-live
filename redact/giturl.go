// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package redact

import (
	"net/url"
	"strings"
)

// RepoURL returns a source-repository or cluster URL with every component
// that can carry a credential removed: userinfo (`https://bot:TOKEN@host`,
// `ssh://user:pass@host`), the whole query string (`?private_token=...`,
// `?access_token=...`), and the fragment. Unlike a key-by-key query filter it
// keeps no query parameter at all, because GitOps controllers accept
// arbitrary provider token parameter names.
//
// The scp-like Git form `[user@]host:path` (`git@github.com:org/repo.git`),
// which net/url cannot parse, is handled explicitly: the user is dropped and
// `host:path` is kept. Any value net/url cannot take apart, or an opaque value
// that carries userinfo, returns "" (fail closed): nothing can prove such a
// string credential-free.
func RepoURL(raw string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	if !strings.Contains(value, "://") {
		if host, path, ok := scpLike(value); ok {
			return host + ":" + stripQueryAndFragment(path)
		}
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return ""
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		if CarriesUserinfo(value) {
			return ""
		}
		return stripQueryAndFragment(value)
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	parsed.RawFragment = ""
	return parsed.String()
}

// scpLike splits the scp-like Git syntax `[user@]host:path`. The authority is
// everything before the first "/"; the host follows its last "@" and must be
// followed by ":" and be a plain host name, so an opaque `scheme:user@host/x`
// value (no ":" after the "@") is not mistaken for it.
func scpLike(value string) (host, path string, ok bool) {
	authority := value
	if slash := strings.IndexByte(value, '/'); slash >= 0 {
		authority = value[:slash]
	}
	start := strings.LastIndexByte(authority, '@') + 1
	colon := strings.IndexByte(authority[start:], ':')
	if colon <= 0 {
		return "", "", false
	}
	host = authority[start : start+colon]
	if !isHostName(host) {
		return "", "", false
	}
	return host, value[start+colon+1:], true
}

// isHostName reports whether value contains only host-name characters.
func isHostName(value string) bool {
	for _, r := range value {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '-':
		default:
			return false
		}
	}
	return value != ""
}

// stripQueryAndFragment cuts value at its first "?" or "#".
func stripQueryAndFragment(value string) string {
	if cut := strings.IndexAny(value, "?#"); cut >= 0 {
		return value[:cut]
	}
	return value
}
