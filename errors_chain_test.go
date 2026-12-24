// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestParseRequestDecodeErrorKeepsCauseWithoutQuotingInput proves a decode
// failure stays redacted in its message while errors.As still reaches the
// decoder's typed error.
func TestParseRequestDecodeErrorKeepsCauseWithoutQuotingInput(t *testing.T) {
	t.Parallel()

	_, err := ParseRequest(strings.NewReader(`{"protocol_version": }`))
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		t.Fatalf("errors.As(%v, *json.SyntaxError) = false, want the decoder cause", err)
	}
	if !strings.HasPrefix(err.Error(), "decode request: ") {
		t.Fatalf("error = %q, want the redacted decode prefix", err)
	}
}

// TestParseSettingsErrorsKeepCauses proves ConfigError unwraps to the decoder
// error for a malformed config, to the target mapping cause for a bad target,
// and to the duration parse error for a bad stale_after.
func TestParseSettingsErrorsKeepCauses(t *testing.T) {
	t.Parallel()

	_, err := ParseSettings(map[string]any{"targets": "oops"}, "", nil)
	var cfgErr ConfigError
	if !errors.As(err, &cfgErr) {
		t.Fatalf("errors.As(%v, ConfigError) = false", err)
	}
	var typeErr *json.UnmarshalTypeError
	if !errors.As(err, &typeErr) {
		t.Fatalf("errors.As(%v, *json.UnmarshalTypeError) = false, want the decoder cause", err)
	}

	target := coverageTargetMap("scope-1")
	target["stale_after"] = "nope"
	_, err = ParseSettings(map[string]any{"targets": []any{target}}, "", nil)
	if err == nil || !strings.HasPrefix(err.Error(), "targets[0]: ") {
		t.Fatalf("ParseSettings(bad stale_after) = %v, want a targets[0] error", err)
	}
	if !errors.As(err, &cfgErr) || cfgErr.Unwrap() == nil {
		t.Fatalf("ConfigError for a bad target has no cause: %v", err)
	}
	if errors.Unwrap(cfgErr.Unwrap()) == nil {
		t.Fatalf("stale_after error %v lost its duration parse cause", err)
	}
}
