// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

// Command collector is the Eshu Kubernetes live collector entrypoint.
//
// With no arguments (or --sdk-stdio) it serves one claim: it reads one
// collector-sdk/v1alpha1 request from stdin, runs the live Kubernetes
// client-go backend (or replays a configured cassette), logs one bounded JSON
// line to stderr, and writes one SDK result to stdout.
//
// With the seed subcommand it writes its own binary and embedded manifest into
// a target directory so an init container can install the component without a
// shell.
package main
