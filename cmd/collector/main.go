// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"time"

	collector "github.com/eshu-hq/eshu-collector-kubernetes-live"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/internal/scopecursor"
	"github.com/eshu-hq/eshu-collector-kubernetes-live/kuberneteslive/clientgo"
	eshuotel "github.com/eshu-hq/eshu-sdk/otel"
	"github.com/go-logr/logr"
	"go.opentelemetry.io/otel"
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
	return runClaimWithOptions(ctx, args, stdin, stdout, stderr, getenv, now, nil, nil)
}

func runClaimWithOptions(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	getenv func(string) string,
	now func() time.Time,
	configureBootstrap func(*eshuotel.CollectorConfig),
	onRuntime func(*eshuotel.CollectorRuntime),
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
		return errors.New("unexpected positional argument")
	}
	request, err := collector.ParseRequest(stdin)
	if err != nil {
		return err
	}
	// Silence OpenTelemetry's global stderr error handler and internal logger
	// so OTLP exporter failures never print plain-text lines to stderr and
	// break canonical JSON stderr purity.
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(error) {}))
	otel.SetLogger(logr.Discard())

	bootstrapCfg := collector.NewBootstrapConfig(stderr)
	if configureBootstrap != nil {
		configureBootstrap(&bootstrapCfg)
	}
	tracedCtx, rt, err := eshuotel.BootstrapCollector(ctx, bootstrapCfg, request.SDKRequest())
	if err != nil {
		// Never echo raw OTLP endpoint URLs or credentials to stderr.
		return errors.New("bootstrap telemetry: invalid OTLP configuration")
	}
	if onRuntime != nil {
		onRuntime(rt)
	}
	defer func() {
		shutdownCtx := context.WithoutCancel(tracedCtx)
		if shutdownErr := rt.Shutdown(shutdownCtx); shutdownErr != nil {
			rt.Logger.WarnContext(shutdownCtx, "collector telemetry shutdown failed",
				slog.String("reason", "shutdown_error"))
		}
	}()
	// The live cluster backend resolves behind the ClientFactory seam: EKS
	// targets through AWS and presigned STS tokens, all others from
	// KUBECONFIG or the in-cluster service account, with a bounded retryable
	// error when neither exists — never the terminal missing-backend shape.
	// Canonical JSON logs (rt.Logger) and live OTEL tracing/metrics wire into
	// both the handler/source and clientgo EKS auth while stdout stays pure
	// JSON collector.Result.
	handler := collector.Handler{
		Now:              now,
		Log:              stderr,
		Logger:           rt.Logger,
		Tracer:           rt.Tracer(collector.TracerName),
		Meter:            rt.Meter(collector.MeterName),
		CollectTelemetry: rt.CollectTelemetry,
		ClientFactory: clientgo.DefaultFactory(
			getenv,
			clientgo.WithLogger(rt.Logger),
			clientgo.WithTracer(rt.Tracer(clientgo.TracerName)),
		),
	}
	result, cursor, err := handler.HandleWithCursor(tracedCtx, request)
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
