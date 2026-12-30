// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestDefaultHTTPClientDoesNotFollowRedirects pins the credential boundary:
// the default (nil-injected) HTTP client must not follow redirects, so a
// redirecting provider cannot forward the Authorization bearer token or the
// X-Scope-OrgID tenant header to another host.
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

			origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

			// The collection error (a surfaced 3xx) is acceptable; the
			// assertion is that the redirect target is never contacted.
			_, _ = client.CollectObservedMetadata(context.Background(), target)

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
