// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

// TestProviderAPIErrorText pins the bounded error vocabulary: no URL, token,
// or body ever renders into an error, only the API status and error type.
func TestProviderAPIErrorText(t *testing.T) {
	t.Parallel()

	if got := (ProviderAPIError{Status: "error", ErrorType: "bad_data"}).Error(); !strings.Contains(got, `"error"`) || !strings.Contains(got, "bad_data") {
		t.Fatalf("Error() = %q, want status and error type", got)
	}
	if got := (ProviderAPIError{ErrorType: "bad_data"}).Error(); !strings.Contains(got, `"error"`) {
		t.Fatalf("Error() = %q, want blank status to read as error", got)
	}
	if got := (ProviderAPIError{Status: "error"}).Error(); strings.Contains(got, ":") {
		t.Fatalf("Error() = %q, want no separator without an error type", got)
	}
	if got := (ProviderAPIError{Status: "error", Operation: "rules"}).FailureOperation(); got != "rules" {
		t.Fatalf("FailureOperation() = %q, want the bounded endpoint token", got)
	}
	if got := (ProviderAPIError{}).FailureOperation(); got != "" {
		t.Fatalf("FailureOperation() = %q, want blank without an operation", got)
	}
}

// TestDecodeReasonNamesTheConfigFault pins the config and request decode error
// vocabulary: wrong-type fields, unknown fields, and raw errors map to closed
// SDK DecodeReason strings without leaking field names or raw error text.
func TestDecodeReasonNamesTheConfigFault(t *testing.T) {
	t.Parallel()

	if _, err := ParseSettings(map[string]any{"targets": "CANARY_WRONG_TYPE"}, "", nil); err == nil {
		t.Fatal("ParseSettings(wrong-type targets) error = nil, want a failure")
	} else {
		const want = "decode prometheus/mimir collector config: field has the wrong type"
		if err.Error() != want {
			t.Fatalf("ParseSettings error = %q, want %q", err.Error(), want)
		}
		if strings.Contains(err.Error(), "targets") || strings.Contains(err.Error(), "CANARY_WRONG_TYPE") {
			t.Fatalf("ParseSettings error = %q leaked field name or value", err.Error())
		}
	}
	if _, err := ParseSettings(map[string]any{"targets": []any{}, "canary_bogus": true}, "", nil); err == nil {
		t.Fatal("ParseSettings(unknown field) error = nil, want a failure")
	} else {
		const want = "decode prometheus/mimir collector config: unknown field"
		if err.Error() != want {
			t.Fatalf("ParseSettings error = %q, want %q", err.Error(), want)
		}
		if strings.Contains(err.Error(), "canary_bogus") {
			t.Fatalf("ParseSettings error = %q leaked unknown field name", err.Error())
		}
	}
	typeErr := &json.UnmarshalTypeError{Value: "string", Field: "CANARY_FIELD_NAME"}
	if got := decodeFailure("decode request", typeErr); got.Error() != "decode request: field has the wrong type" || strings.Contains(got.Error(), "CANARY_FIELD_NAME") {
		t.Fatalf("decodeFailure(UnmarshalTypeError) = %q, want closed-set type reason", got.Error())
	}
	if got := decodeFailure("decode request", errors.New("CANARY_RAW_BOOM")); got.Error() != "decode request: malformed JSON" || strings.Contains(got.Error(), "CANARY_RAW_BOOM") {
		t.Fatalf("decodeFailure(raw error) = %q, want closed-set malformed JSON reason", got.Error())
	}
}

// TestSourceRefURIRedactsSensitiveQueryKeys pins the SDK urlredact.SanitizeURL
// integration on emitted fact SourceRef URIs: userinfo, sensitive query keys,
// and fragments drop while ordinary query parameters survive.
func TestSourceRefURIRedactsSensitiveQueryKeys(t *testing.T) {
	t.Parallel()

	ctx := coverageEnvelopeContext()
	ctx.SourceURI = "https://user:pass@metrics:9090/api?token=s1&API_KEY=s2&password=s3&secret=s4&auth=s5&x-amz-signature=s6&job=node#frag"
	fact, err := newSourceInstanceFact(ctx, SourceInstance{}, CollectionStats{})
	if err != nil {
		t.Fatalf("newSourceInstanceFact() error = %v", err)
	}
	got := fact.SourceRef.URI
	for _, leaked := range []string{"user", "pass", "s1", "s2", "s3", "s4", "s5", "s6", "frag"} {
		if strings.Contains(got, leaked) {
			t.Errorf("SourceRef.URI = %q leaked %q", got, leaked)
		}
	}
	if got != "https://metrics:9090/api?job=node" {
		t.Errorf("SourceRef.URI = %q, want %q", got, "https://metrics:9090/api?job=node")
	}
}

// TestTargetConfigStringRedactsCredentials pins the anti-leak contract: both
// verbs name the scope and neither renders the token, tenant, or URL.
func TestTargetConfigStringRedactsCredentials(t *testing.T) {
	t.Parallel()

	target := TargetConfig{
		ScopeID: "prometheus:smoke:prod", BaseURL: "http://secret-host:9090",
		Token: "super-secret", TenantID: "tenant-acme",
	}
	for _, rendered := range []string{target.String(), target.GoString()} {
		if !strings.Contains(rendered, "prometheus:smoke:prod") {
			t.Fatalf("rendered = %q, want the scope", rendered)
		}
		for _, leaked := range []string{"super-secret", "tenant-acme", "secret-host"} {
			if strings.Contains(rendered, leaked) {
				t.Fatalf("rendered = %q, must not contain %q", rendered, leaked)
			}
		}
	}
}
