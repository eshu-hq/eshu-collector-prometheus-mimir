// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"os"
	"strings"
	"testing"
)

// TestRequestExampleDecodesAndValidates proves the committed
// request.example.json fixture decodes as a host request and its config
// validates against the claim scope it names.
func TestRequestExampleDecodesAndValidates(t *testing.T) {
	t.Parallel()

	raw, err := os.ReadFile("request.example.json")
	if err != nil {
		t.Fatal(err)
	}
	request, err := ParseRequest(strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("ParseRequest(request.example.json) error = %v", err)
	}
	if request.Claim.CollectorKind != CollectorKind {
		t.Fatalf("CollectorKind = %q, want %q", request.Claim.CollectorKind, CollectorKind)
	}
	getenv := func(string) string { return "" }
	settings, err := ParseSettings(request.Config, request.Claim.Scope.ID, getenv)
	if err != nil {
		t.Fatalf("ParseSettings(request.example.json config) error = %v", err)
	}
	if len(settings.Targets) != 1 || settings.Targets[0].ScopeID != request.Claim.Scope.ID {
		t.Fatalf("Targets = %+v, want one target for claim scope %q", settings.Targets, request.Claim.Scope.ID)
	}
}
