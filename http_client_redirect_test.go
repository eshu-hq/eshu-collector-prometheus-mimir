// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/eshu-hq/eshu-sdk/collector/transport"
)

// TestDefaultHTTPClientDoesNotFollowRedirects pins the credential boundary:
// the default (nil-injected) HTTP client must not follow redirects, so a
// redirecting provider cannot forward the Authorization bearer token or the
// X-Scope-OrgID tenant header to another host, and refused 3xx responses
// classify as terminal failures.
func TestDefaultHTTPClientDoesNotFollowRedirects(t *testing.T) {
	t.Parallel()

	for _, status := range []int{http.StatusFound, http.StatusTemporaryRedirect} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			t.Parallel()

			var victimHits atomic.Int64
			var victimAuth atomic.Value
			var victimOrg atomic.Value
			victim := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				victimHits.Add(1)
				victimAuth.Store(r.Header.Get("Authorization"))
				victimOrg.Store(r.Header.Get("X-Scope-OrgID"))
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"status":"success","data":{}}`))
			}))
			defer victim.Close()

			var originHits atomic.Int64
			var originAuth atomic.Value
			var originOrg atomic.Value
			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				originHits.Add(1)
				originAuth.Store(r.Header.Get("Authorization"))
				originOrg.Store(r.Header.Get("X-Scope-OrgID"))
				http.Redirect(w, r, victim.URL+r.URL.RequestURI(), status)
			}))
			defer origin.Close()

			client, err := NewHTTPClient(HTTPClientConfig{BaseURL: origin.URL})
			if err != nil {
				t.Fatalf("NewHTTPClient() error = %v, want nil", err)
			}
			target := coverageClientTarget(t, origin.URL, 10)
			target.Token = "test-token"
			target.TenantID = "test-tenant"

			_, err = client.CollectObservedMetadata(context.Background(), target)
			var httpErr transport.HTTPError
			if !errors.As(err, &httpErr) || httpErr.StatusCode != status {
				t.Fatalf("CollectObservedMetadata() error = %v, want transport.HTTPError with status %d", err, status)
			}
			failure := classifiedProviderFailure(err)
			if failure.FailureClass() != string(transport.FailureTerminal) || !failure.TerminalFailure() {
				t.Fatalf("classifiedProviderFailure() = (%q, terminal=%v), want (%q, true)", failure.FailureClass(), failure.TerminalFailure(), transport.FailureTerminal)
			}

			if got := originHits.Load(); got != 1 {
				t.Fatalf("origin received %d requests, want 1", got)
			}
			if got, _ := originAuth.Load().(string); got != "Bearer test-token" {
				t.Fatalf("origin Authorization = %q, want %q", got, "Bearer test-token")
			}
			if got, _ := originOrg.Load().(string); got != "test-tenant" {
				t.Fatalf("origin X-Scope-OrgID = %q, want %q", got, "test-tenant")
			}
			if got := victimHits.Load(); got != 0 {
				t.Errorf("redirect target received %d requests, want 0", got)
			}
			if got, _ := victimAuth.Load().(string); got != "" {
				t.Errorf("redirect target received Authorization %q, want none", got)
			}
			if got, _ := victimOrg.Load().(string); got != "" {
				t.Errorf("redirect target received X-Scope-OrgID %q, want none", got)
			}
		})
	}
}
