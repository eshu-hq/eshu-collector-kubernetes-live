// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Package redact provides fail-closed URL credential redaction for
// repository, chart, and cluster endpoint strings emitted by the Kubernetes
// live collector.
//
// RepoURL strips userinfo, query strings, fragments, and path matrix
// parameters from standard URLs and scp-like Git references, returning the
// empty string whenever an "@" (literal or percent-encoded) remains outside a
// recognized authority so unparseable or malformed credential-bearing strings
// never leak into emitted facts.
package redact
