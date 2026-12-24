// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package redact

import (
	"net/url"
	"strings"

	"github.com/eshu-hq/eshu-sdk/collector/urlredact"
)

// RepoURL returns a source-repository or cluster URL with every component
// that can carry a credential removed: userinfo (`https://bot:TOKEN@host`,
// `ssh://user:pass@host`), the whole query string (`?private_token=...`,
// `?access_token=...`), the fragment, and path matrix parameters
// (`;jsessionid=...`). Unlike a key-by-key query filter it keeps no query
// parameter at all, because GitOps controllers accept arbitrary provider
// token parameter names.
//
// The scp-like Git form `[user@]host:path` (`git@github.com:org/repo.git`),
// which net/url cannot parse, is handled explicitly: the user is dropped and
// `host:path` is kept. Any value net/url cannot take apart, or any value
// that still carries an "@", literally or as `%40`, outside the userinfo
// net/url recognises (a scheme typo such as `https:/bot:TOKEN@host`, a
// schemeless `TOKEN@host/repo`, or a numeric "port" such as
// `https://bot:12345/TOKEN@host` that pushes the userinfo into the path),
// returns "" (fail closed): nothing can prove such a string credential-free.
// The check runs before the query, fragment, and matrix parameters are cut,
// so `https://TOKEN?x@host/repo` or `TOKEN;x@host/repo` cannot hide the "@"
// in a part that is then thrown away.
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
		if urlredact.CarriesUserinfo(value) || carriesAt(value) {
			return ""
		}
		return stripQueryAndFragment(value)
	}
	if strings.ContainsAny(parsed.Host, "@;") || carriesAt(parsed.Host) || carriesAt(parsed.Opaque) ||
		carriesAt(parsed.Path) || carriesAt(parsed.RawPath) || carriesAt(parsed.RawQuery) ||
		carriesAt(parsed.Fragment) || carriesAt(parsed.RawFragment) {
		return ""
	}
	parsed.Path = stripQueryAndFragment(parsed.Path)
	parsed.RawPath = stripQueryAndFragment(parsed.RawPath)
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
// value (no ":" after the "@") is not mistaken for it. A value that carries
// an "@" outside that authority (`https:/bot:TOKEN@host`, or an scp password
// containing "/") is never scp-like, and neither is one whose path still
// carries an "@" or reads as a URL (`host:https://...`).
func scpLike(value string) (host, path string, ok bool) {
	authority := value
	if slash := strings.IndexByte(value, '/'); slash >= 0 {
		authority = value[:slash]
	}
	start := strings.LastIndexByte(authority, '@') + 1
	if start == 0 && carriesAt(value) {
		return "", "", false
	}
	colon := strings.IndexByte(authority[start:], ':')
	if colon <= 0 {
		return "", "", false
	}
	host = authority[start : start+colon]
	if !isHostName(host) {
		return "", "", false
	}
	path = value[start+colon+1:]
	if carriesAt(path) || hasSchemePrefix(path) {
		return "", "", false
	}
	return host, path, true
}

// carriesAt reports whether value holds an "@" literally or percent-encoded
// (`%40`), or has an escape that cannot be decoded: any of them can hide
// userinfo, so a fail-closed caller drops the value.
func carriesAt(value string) bool {
	if strings.Contains(value, "@") {
		return true
	}
	decoded, err := url.PathUnescape(value)
	return err != nil || strings.Contains(decoded, "@")
}

// hasSchemePrefix reports whether value starts with `scheme:/`.
func hasSchemePrefix(value string) bool {
	colon := strings.Index(value, ":/")
	if colon <= 0 {
		return false
	}
	for i, r := range value[:colon] {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case i > 0 && (r >= '0' && r <= '9' || r == '+' || r == '-' || r == '.'):
		default:
			return false
		}
	}
	return true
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

// stripQueryAndFragment cuts value at its first "?", "#", or ";" (a path
// matrix parameter such as `;jsessionid=...`).
func stripQueryAndFragment(value string) string {
	if cut := strings.IndexAny(value, "?#;"); cut >= 0 {
		return value[:cut]
	}
	return value
}
