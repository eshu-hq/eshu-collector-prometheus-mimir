// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

// Command collector is the Eshu Prometheus-Mimir collector binary.
//
// With no arguments (or --sdk-stdio) it serves one claim through the
// component-extension host process runner: it reads one bounded
// collector-sdk/v1alpha1 request from stdin and writes one result to stdout.
// The seed subcommand stages this binary and the embedded component manifest
// into the host init container directory.
package main
