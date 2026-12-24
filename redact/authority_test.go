// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package redact

// These tests pin the shared eshu-sdk urlredact authority helpers this package
// delegates to (RepoURL and the collector envelope use them), so a future SDK
// bump that weakens credential redaction fails here, not in production.

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/collector/urlredact"
)

func TestAuthorityReadsUserinfoFromDirectParse(t *testing.T) {
	t.Parallel()

	parsed, rewritten, err := urlredact.Authority("https://user:pass@example.com/x")
	if err != nil {
		t.Fatalf("urlredact.Authority() error = %v", err)
	}
	if rewritten {
		t.Fatal("rewritten = true, want false for a direct authority parse")
	}
	if parsed.User == nil {
		t.Fatal("parsed.User = nil, want the userinfo the URL spells")
	}
}

func TestAuthorityReparsesOpaqueBodiesShapedLikeAnAuthority(t *testing.T) {
	t.Parallel()

	// Without the "//" rewrite net/url reads scheme "svc" with the password
	// in Opaque and reports no credential at all.
	parsed, rewritten, err := urlredact.Authority("svc:PASSWORD@h.internal:5432/tool")
	if err != nil {
		t.Fatalf("urlredact.Authority() error = %v", err)
	}
	if !rewritten {
		t.Fatal("rewritten = false, want true for an opaque authority-shaped body")
	}
	if parsed.User == nil {
		t.Fatal("parsed.User = nil, want the password Authority re-parsed for")
	}
}

func TestAuthorityLeavesNonAuthorityOpaqueBodiesAlone(t *testing.T) {
	t.Parallel()

	for _, value := range []string{"mcp:tool/name", "pkg:npm/lodash@4.17.21", "https://example.com/x"} {
		_, rewritten, err := urlredact.Authority(value)
		if err != nil {
			t.Fatalf("urlredact.Authority(%q) error = %v", value, err)
		}
		if rewritten {
			t.Fatalf("rewritten = true for %q, want the direct parse kept", value)
		}
	}
}

func TestAuthorityErrorsNeverRepeatTheValue(t *testing.T) {
	t.Parallel()

	const secret = "SECRET-HOST-7734"
	_, _, err := urlredact.Authority("http://" + secret + ":badport/")
	if err == nil {
		t.Fatal("urlredact.Authority() error = nil, want the bad port rejected")
	}
	if strings.Contains(err.Error(), secret) {
		t.Fatalf("error repeats the input host: %v", err)
	}
	if strings.Contains(err.Error(), "badport") {
		t.Fatalf("error repeats the input port: %v", err)
	}
}

func TestCarriesUserinfoFindsCredentialsInBothReadings(t *testing.T) {
	t.Parallel()

	for _, value := range []string{
		"https://user:pass@example.com/x",
		"svc:PASSWORD@h.internal:5432/tool",
		"mailto:user@example.com",
	} {
		if !urlredact.CarriesUserinfo(value) {
			t.Fatalf("urlredact.CarriesUserinfo(%q) = false, want true", value)
		}
	}
}

func TestCarriesUserinfoClearsPlainValues(t *testing.T) {
	t.Parallel()

	for _, value := range []string{
		"https://example.com/x",
		"mcp:tool/name",
		"pkg:npm/lodash@4.17.21",
	} {
		if urlredact.CarriesUserinfo(value) {
			t.Fatalf("urlredact.CarriesUserinfo(%q) = true, want false", value)
		}
	}
}

func TestCarriesUserinfoFailsClosedOnUnparseableValues(t *testing.T) {
	t.Parallel()

	if !urlredact.CarriesUserinfo("http://example.com/\x7f") {
		t.Fatal("urlredact.CarriesUserinfo(unparseable) = false, want fail-closed true")
	}
}

// TestCarriesUserinfoReadsOnlyTheFirstOpaqueSegment pins, through the public
// predicate, that only an authority-shaped first opaque segment can carry
// userinfo: the SDK keeps the segment check private.
func TestCarriesUserinfoReadsOnlyTheFirstOpaqueSegment(t *testing.T) {
	t.Parallel()

	cases := map[string]bool{
		"svc:tool":                      false,
		"svc:PASSWORD@h:5432":           true,
		"svc:a@b/c":                     true,
		"svc:a/b@c":                     false,
		"svc:npm/lodash@4.17":           false,
		"svc:" + strings.Repeat("x", 8): false,
	}
	for value, want := range cases {
		if got := urlredact.CarriesUserinfo(value); got != want {
			t.Errorf("CarriesUserinfo(%q) = %v, want %v", value, got, want)
		}
	}
}

func TestParseErrorReasonKeepsStaticMessages(t *testing.T) {
	t.Parallel()

	for _, msg := range []string{
		"missing protocol scheme",
		"empty url",
		"invalid URI for request",
		"first path segment in URL cannot contain colon",
		"net/url: invalid control character in URL",
		"net/url: invalid userinfo",
		"invalid IP-literal",
		"missing ']' in host",
	} {
		if got := urlredact.ParseErrorReason(errors.New(msg)); got != msg {
			t.Errorf("urlredact.ParseErrorReason(%q) = %q, want it verbatim", msg, got)
		}
	}
}

func TestParseErrorReasonStripsQuotedInput(t *testing.T) {
	t.Parallel()

	if got := urlredact.ParseErrorReason(errors.New(`invalid port ":secret" after host`)); got != "invalid port after host" {
		t.Errorf("port reason = %q, want the fixed text", got)
	}
	if got := urlredact.ParseErrorReason(errors.New(`invalid host: "secret-host"`)); got != "invalid host" {
		t.Errorf("host reason = %q, want the fixed text", got)
	}
	if got := urlredact.ParseErrorReason(url.EscapeError("%zz")); got != "invalid URL escape" {
		t.Errorf("escape reason = %q, want the fixed text", got)
	}
	if got := urlredact.ParseErrorReason(url.InvalidHostError("secrethost")); got != "invalid character in host name" {
		t.Errorf("host-char reason = %q, want the fixed text", got)
	}
}

func TestParseErrorReasonFailsClosedOnUnknownMessages(t *testing.T) {
	t.Parallel()

	if got := urlredact.ParseErrorReason(errors.New("a message a future Go version adds")); got != "malformed URL" {
		t.Errorf("unknown reason = %q, want fail-closed malformed URL", got)
	}
}

func TestParseErrorReasonUnwrapsURLErrors(t *testing.T) {
	t.Parallel()

	inner := &url.Error{Op: "parse", URL: "http://secret/", Err: errors.New("empty url")}
	if got := urlredact.ParseErrorReason(inner); got != "empty url" {
		t.Errorf("wrapped reason = %q, want the inner static message", got)
	}
}
