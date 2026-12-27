// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	collector "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/internal/scopecursor"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive/clientgo"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv); err != nil {
		fmt.Fprintf(os.Stderr, "collector: %v\n", err)
		os.Exit(1)
	}
}

// run dispatches on the first argument: "seed" installs the binary and
// manifest, anything else serves one claim.
func run(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	getenv func(string) string,
) error {
	if len(args) > 0 && args[0] == "seed" {
		return runSeed(args[1:], stdout, getenv)
	}
	return runClaim(ctx, args, stdin, stdout, stderr, getenv, time.Now)
}

func runClaim(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	getenv func(string) string,
	now func() time.Time,
) error {
	flags := flag.NewFlagSet("collector", flag.ContinueOnError)
	flags.SetOutput(stderr)
	// --sdk-stdio is the documented process-adapter argument. Serving one
	// claim from stdin is the only claim mode, so the flag only has to parse.
	flags.Bool("sdk-stdio", true, "read one collector SDK host request from stdin")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q", flags.Arg(0))
	}
	request, err := collector.ParseRequest(stdin)
	if err != nil {
		return err
	}
	// The live cluster backend resolves behind the ClientFactory seam: EKS
	// targets through AWS and presigned STS tokens, all others from
	// KUBECONFIG or the in-cluster service account, with a bounded retryable
	// error when neither exists — never the terminal missing-backend shape.
	// Wire a JSON slog logger on stderr so EKS auth failures match the
	// handler's structured stderr lines instead of slog.Default text.
	handler := collector.Handler{
		Now: now,
		Log: stderr,
		ClientFactory: clientgo.DefaultFactory(
			getenv,
			clientgo.WithLogger(slog.New(slog.NewJSONHandler(stderr, nil))),
		),
	}
	result, cursor, err := handler.HandleWithCursor(ctx, request)
	if err != nil {
		return err
	}
	// Encode writes the result with the optional additive top-level cursor
	// object (eshu-hq/eshu#13386). With no cursor the bytes equal
	// json.Marshal(result); a cursor on a retryable or terminal result is
	// refused before any byte is written.
	if err := scopecursor.Encode(stdout, result, cursor); err != nil {
		return fmt.Errorf("write result: %w", err)
	}
	return nil
}
