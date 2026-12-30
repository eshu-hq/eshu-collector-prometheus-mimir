// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"strings"
	"testing"
)

func TestNewHTTPClientEnforcesHTTPSForNonLoopbackHosts(t *testing.T) {
	t.Parallel()

	rejected := []string{
		"http://example.com",
		"http://example.com:9090",
		"HTTP://example.com",
		"http://10.0.0.1",
		"http://10.0.0.1:9090",
		"http://[2001:db8::1]",
		"http://[2001:db8::1]:9090",
		"http://localho\u017ft",
		"http://localhost.example.com",
		"http://evil.localhost",
		"http://127.0.0.1.example.com",
		"http://localhost.",
		"http://0.0.0.0",
		"http://[::]",
	}
	for _, rawURL := range rejected {
		t.Run("reject_"+rawURL, func(t *testing.T) {
			t.Parallel()
			_, err := NewHTTPClient(HTTPClientConfig{BaseURL: rawURL})
			if err == nil {
				t.Fatalf("NewHTTPClient(%q) error = nil, want non-loopback HTTP rejection", rawURL)
			}
			if !strings.Contains(err.Error(), "base_url must use https unless the host is loopback") {
				t.Fatalf("NewHTTPClient(%q) error = %q, want loopback HTTPS message", rawURL, err.Error())
			}
			if strings.Contains(err.Error(), "example.com") {
				t.Fatalf("NewHTTPClient(%q) error = %q, must not leak hostname", rawURL, err.Error())
			}
		})
	}

	allowed := []string{
		"http://localhost",
		"http://localhost:9090",
		"http://LOCALHOST:9090",
		"http://127.0.0.1",
		"http://127.0.0.1:9090",
		"http://127.0.0.2:9090",
		"http://[::1]",
		"http://[::1]:9090",
		"https://example.com",
		"https://10.0.0.1",
		"https://[2001:db8::1]",
	}
	for _, rawURL := range allowed {
		t.Run("allow_"+rawURL, func(t *testing.T) {
			t.Parallel()
			if _, err := NewHTTPClient(HTTPClientConfig{BaseURL: rawURL}); err != nil {
				t.Fatalf("NewHTTPClient(%q) error = %v, want nil", rawURL, err)
			}
		})
	}
}
