// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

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

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	sdkseed "github.com/eshu-hq/eshu-sdk/collector/seed"

	collector "github.com/eshu-hq/eshu-collector-prometheus-mimir"
)

func main() {
	if err := run(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, os.Getenv); err != nil {
		if len(os.Args) > 1 && os.Args[1] == "seed" {
			fmt.Fprintf(os.Stderr, "collector: %v\n", err)
		}
		os.Exit(1)
	}
}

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

// runSeed implements the `seed` subcommand used by the component-extension
// host init container: it stages this binary and the embedded component
// manifest into the --dest directory through the shared SDK seed command,
// stamping --image-ref (or COLLECTOR_IMAGE_REF) into the manifest.
func runSeed(args []string, stdout io.Writer, getenv func(string) string) error {
	self, err := os.Executable()
	if err != nil {
		return fmt.Errorf("seed: locate binary: %w", err)
	}
	return sdkseed.Run(args, stdout, getenv, self, collector.ManifestYAML)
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
	return runClaimWithOptions(ctx, args, stdin, stdout, stderr, getenv, now, defaultClaimOptions())
}

func runClaimWithOptions(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout io.Writer,
	stderr io.Writer,
	getenv func(string) string,
	now func() time.Time,
	opts claimOptions,
) error {
	silenceOTELGlobals()

	flags := flag.NewFlagSet("collector", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	flags.Bool("sdk-stdio", true, "read one collector SDK host request from stdin")
	if err := flags.Parse(args); err != nil {
		newCanonicalLogger(stderr).ErrorContext(
			context.WithoutCancel(ctx),
			"invalid collector flags",
			slog.String(collector.LabelReason, collector.ReasonInvalidFlags),
		)
		return errors.New("invalid collector flags")
	}
	if flags.NArg() > 0 {
		newCanonicalLogger(stderr).ErrorContext(
			context.WithoutCancel(ctx),
			"unexpected positional argument",
			slog.String(collector.LabelReason, collector.ReasonUnexpectedArgument),
		)
		return errors.New("unexpected argument")
	}
	request, err := collector.ParseRequest(stdin)
	if err != nil {
		newCanonicalLogger(stderr).ErrorContext(
			context.WithoutCancel(ctx),
			"parse collector request failed",
			slog.String(collector.LabelReason, collector.ReasonRequestParseFailed),
		)
		return err
	}

	sdkReq := sdk.Request{
		ProtocolVersion: request.ProtocolVersion,
		Claim:           request.Claim,
		Contract:        request.Contract,
		Config:          request.Config,
		TraceContext:    resolveRequestTraceContext(request.TraceContext, getenv),
	}
	tracedCtx, backend, tel := bootstrapCollectorRuntime(ctx, sdkReq, stderr, opts)

	handler := collector.Handler{
		Getenv:    getenv,
		Now:       now,
		Telemetry: tel,
		Logger:    backend.logger,
	}
	result := handler.Handle(tracedCtx, request)
	result.Telemetry = finalizeTelemetry(tracedCtx, backend.logger, backend.collect, backend.shutdown)

	payload, err := encodeResultWithByteCap(tracedCtx, backend.logger, result, opts.maxResultBytes)
	if err != nil {
		return err
	}
	if _, err := stdout.Write(payload); err != nil {
		backend.logger.ErrorContext(
			context.WithoutCancel(tracedCtx),
			"write collector result failed",
			slog.String(collector.LabelReason, collector.ReasonResultWriteFailed),
		)
		return errors.New("write result failed")
	}
	return nil
}
