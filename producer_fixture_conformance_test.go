// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
	"github.com/eshu-hq/eshu-sdk/collector/conformance"
	"github.com/eshu-hq/eshu-sdk/factschema/fixturepack"
	"gopkg.in/yaml.v3"
)

const (
	producerFixturePath    = "testdata/conformance/producer-fixture.json"
	producerFixturePinPath = "testdata/conformance/producer-fixture.pin.json"
)

type conformanceRoundTripper struct {
	targetHost string
	serverURL  *url.URL
	base       http.RoundTripper
}

func (rt conformanceRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.EqualFold(req.URL.Hostname(), rt.targetHost) {
		return nil, fmt.Errorf("unexpected outbound host %q (offline conformance permits only %q)", req.URL.Hostname(), rt.targetHost)
	}
	cloned := req.Clone(req.Context())
	cloned.URL.Scheme = rt.serverURL.Scheme
	cloned.URL.Host = rt.serverURL.Host
	cloned.Host = rt.serverURL.Host
	return rt.base.RoundTrip(cloned)
}

func loadConformanceManifest(t *testing.T) conformance.Manifest {
	t.Helper()
	raw, err := os.ReadFile("manifest.yaml")
	if err != nil {
		t.Fatalf("read manifest.yaml: %v", err)
	}
	var manifest conformance.Manifest
	if err := yaml.Unmarshal(raw, &manifest); err != nil {
		t.Fatalf("decode manifest.yaml into conformance.Manifest: %v", err)
	}
	return manifest
}

func newConformanceHTTPClient(t *testing.T, server *httptest.Server, targetHost string) *http.Client {
	t.Helper()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatalf("parse httptest server URL: %v", err)
	}
	base := server.Client().Transport
	if base == nil {
		base = http.DefaultTransport
	}
	return &http.Client{
		Transport:     conformanceRoundTripper{targetHost: targetHost, serverURL: parsed, base: base},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func conformancePrometheusServer(t *testing.T, wantBearer string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	checkAuth := func(r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+wantBearer {
			t.Errorf("%s Authorization = %q, want Bearer <token>", r.URL.Path, got)
		}
	}
	mux.HandleFunc("/api/v1/targets", func(w http.ResponseWriter, r *http.Request) {
		checkAuth(r)
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"activeTargets": []map[string]any{
					{
						"discoveredLabels": map[string]any{
							"__address__":      "checkout.example.test:8443",
							"__metrics_path__": "/metrics",
						},
						"labels": map[string]any{
							"job":        "checkout-api",
							"namespace":  "payments",
							"service":    "checkout",
							"cluster":    "prod-us-east",
							"instance":   "checkout.example.test:8443",
							"user_email": "alice@example.test",
						},
						"scrapePool": "payments/checkout",
						"scrapeUrl":  "https://scrapeuser:scrapepass@checkout.example.test:8443/metrics?token=placeholder-tok#frag",
						"health":     "up",
						"lastScrape": "2026-10-01T11:50:00Z",
					},
					{
						"discoveredLabels": map[string]any{
							"__address__": "billing.example.test:8443",
						},
						"labels": map[string]any{
							"job":       "billing-api",
							"namespace": "payments",
							"service":   "billing",
							"cluster":   "prod-us-east",
						},
						"scrapePool": "payments/billing",
						"scrapeUrl":  "https://billing.example.test:8443/metrics",
						"health":     "down",
						"lastScrape": "2026-10-01T09:00:00Z",
						"lastError":  "connection refused to secret-internal-host",
					},
				},
			},
		})
	})
	mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, r *http.Request) {
		checkAuth(r)
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"groups": []map[string]any{
					{
						"name": "payments.alerts",
						"file": "/etc/prometheus/rules/payments.yaml",
						"rules": []map[string]any{
							{
								"name":           "CheckoutHighErrorRate",
								"type":           "alerting",
								"state":          "firing",
								"health":         "ok",
								"duration":       300,
								"query":          `sum by (service, namespace) (rate(http_requests_total{service="checkout", namespace="payments", code=~"5..", user_email="pii@example.test"}[5m])) > 0.05`,
								"lastEvaluation": "2026-10-01T11:55:00Z",
								"labels": map[string]any{
									"severity":       "critical",
									"service":        "checkout",
									"namespace":      "payments",
									"team":           "core-payments",
									"env":            "prod",
									"component":      "api",
									"customer_email": "drop-me@example.test",
								},
								"annotations": map[string]any{
									"summary":       "Checkout 5xx error rate above 5%",
									"runbook_url":   "https://user:pass@runbooks.example.test/checkout?token=secret-rb#top",
									"private_notes": "do not emit private notes",
								},
								"alerts": []map[string]any{
									{"state": "firing", "activeAt": "2026-10-01T11:50:00Z"},
								},
							},
						},
					},
					{
						"name": "payments.recording",
						"file": "/etc/prometheus/rules/recording.yaml",
						"rules": []map[string]any{
							{
								"name":           "job:http_requests:rate5m",
								"type":           "recording",
								"health":         "ok",
								"query":          `sum by (job, namespace) (rate(http_requests_total{namespace="payments"}[5m]))`,
								"lastEvaluation": "2026-10-01T11:55:00Z",
								"labels": map[string]any{
									"service":   "checkout",
									"namespace": "payments",
								},
							},
						},
					},
				},
			},
		})
	})
	mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, r *http.Request) {
		checkAuth(r)
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"alerts": []map[string]any{
					{
						"labels": map[string]any{
							"alertname":  "CheckoutHighErrorRate",
							"severity":   "critical",
							"service":    "checkout",
							"namespace":  "payments",
							"team":       "core-payments",
							"user_email": "alert-pii@example.test",
						},
						"annotations": map[string]any{
							"summary":       "Checkout 5xx error rate above 5%",
							"runbook_url":   "https://user:pass@runbooks.example.test/checkout?api_key=abc#s",
							"internal_note": "secret-note",
						},
						"state":        "firing",
						"activeAt":     "2026-10-01T11:50:00Z",
						"value":        "1.25e-01",
						"generatorURL": "https://admin:pw@prometheus.example.test/graph?g0.expr=secret_metric&g0.tab=1#hash",
					},
				},
			},
		})
	})
	mux.HandleFunc("/api/v1/query", func(w http.ResponseWriter, r *http.Request) {
		checkAuth(r)
		writeCoverageJSON(t, w, map[string]any{
			"status": "success",
			"data": map[string]any{
				"resultType": "vector",
				"result": []map[string]any{
					{
						"metric": map[string]any{
							"client":           "frontend",
							"server":           "checkout",
							"client_namespace": "edge",
							"server_namespace": "payments",
							"connection_type":  "http",
							"user_email":       "drop-edge@example.test",
						},
						"value": []any{1727784000, "14.5"},
					},
				},
			},
		})
	})
	return httptest.NewServer(mux)
}

func conformanceMimirServer(t *testing.T, wantBearer, wantTenant string) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	checkHeaders := func(r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer "+wantBearer {
			t.Errorf("%s Authorization = %q, want Bearer <token>", r.URL.Path, got)
		}
		if got := r.Header.Get("X-Scope-OrgID"); got != wantTenant {
			t.Errorf("%s X-Scope-OrgID = %q, want %q", r.URL.Path, got, wantTenant)
		}
	}
	mux.HandleFunc("/api/v1/targets", func(w http.ResponseWriter, _ *http.Request) {
		t.Error("mimir must never request /api/v1/targets")
		w.WriteHeader(http.StatusNotFound)
	})
	labelValues := map[string][]string{
		"job":       {"checkout-api", "gateway"},
		"namespace": {"edge", "payments"},
		"service":   {"checkout", "frontend"},
		"cluster":   {"prod-us"},
	}
	for label, values := range labelValues {
		vals := values
		mux.HandleFunc("/api/v1/label/"+label+"/values", func(w http.ResponseWriter, r *http.Request) {
			checkHeaders(r)
			writeCoverageJSON(t, w, map[string]any{"status": "success", "data": vals})
		})
	}
	mux.HandleFunc("/api/v1/rules", func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(r)
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"groups": []any{}}})
	})
	mux.HandleFunc("/api/v1/alerts", func(w http.ResponseWriter, r *http.Request) {
		checkHeaders(r)
		writeCoverageJSON(t, w, map[string]any{"status": "success", "data": map[string]any{"alerts": []any{}}})
	})
	return httptest.NewServer(mux)
}

func conformanceCollectFn(
	fixedNow time.Time,
	routedClient *http.Client,
	env map[string]string,
	claim sdk.Claim,
	contract sdk.Contract,
	cfg map[string]any,
) func() (sdk.Result, error) {
	return func() (sdk.Result, error) {
		handler := Handler{
			Now:    func() time.Time { return fixedNow },
			Getenv: func(key string) string { return env[key] },
			NewClient: func(target TargetConfig) (EvidenceClient, error) {
				return NewHTTPClient(HTTPClientConfig{
					BaseURL: target.BaseURL,
					Client:  routedClient,
					Now:     func() time.Time { return fixedNow },
				})
			},
		}
		res := handler.Handle(context.Background(), Request{
			ProtocolVersion: sdk.ProtocolVersionV1Alpha1,
			Claim:           claim,
			Contract:        contract,
			Config:          cfg,
		})
		if res.State != sdk.ResultComplete {
			return res, fmt.Errorf("unexpected result state %q (statuses=%+v)", res.State, res.Statuses)
		}
		return res, nil
	}
}

// TestProducerFixtureConformance exercises the real Handler.Handle -> HTTPClient
// collection path offline against local stub servers, verifying all six
// manifest-declared fact kinds against manifest.yaml, fixturepack.Schemas(),
// Contract(), two-run determinism, share-safety, placeholder-host enforcement,
// and committed producer-fixture artifacts.
func TestProducerFixtureConformance(t *testing.T) {
	t.Parallel()

	fixedNow := time.Date(2026, 10, 1, 12, 0, 0, 0, time.UTC)
	fixedDeadline := time.Date(2026, 10, 1, 13, 0, 0, 0, time.UTC)
	manifest := loadConformanceManifest(t)
	contract := Contract()
	schemas := fixturepack.Schemas()

	const bearerPlaceholder = "conformance-bearer-placeholder"
	server := conformancePrometheusServer(t, bearerPlaceholder)
	defer server.Close()
	routedClient := newConformanceHTTPClient(t, server, "prometheus.example.test")

	claim := sdk.Claim{
		ComponentID:   ComponentID,
		InstanceID:    "collector-prometheus-conformance",
		CollectorKind: CollectorKind,
		SourceSystem:  SourceSystem,
		Scope:         sdk.Scope{ID: "prometheus:conformance:prod", Kind: ScopeKindMetricSource},
		SourceRunID:   "conformance-run-1",
		GenerationID:  "prometheus-mimir:conformance:1",
		WorkItemID:    "conformance-work-1",
		FencingToken:  "fence-1",
		Attempt:       1,
		Deadline:      fixedDeadline,
		ConfigHandle:  "conformance-config",
	}
	cfg := map[string]any{
		"targets": []any{
			map[string]any{
				"provider":              ProviderPrometheus,
				"scope_id":              claim.Scope.ID,
				"instance_id":           "prometheus-conformance",
				"base_url":              "https://prometheus.example.test",
				"token_env":             "CONFORMANCE_PROM_TOKEN",
				"resource_limit":        100,
				"stale_after":           "1h",
				"declared_ids":          []any{"payments.alerts:CheckoutHighErrorRate"},
				"observed_only_hint":    true,
				"collect_service_graph": true,
				"service_graph_window":  "5m",
				"enabled":               true,
			},
		},
	}

	collect := conformanceCollectFn(fixedNow, routedClient, map[string]string{"CONFORMANCE_PROM_TOKEN": bearerPlaceholder}, claim, contract, cfg)

	baseOpts := conformance.ProducerFixtureOptions{
		PayloadSchemas:          schemas,
		Contract:                &contract,
		Manifest:                &manifest,
		CoreFacts:               trustedCoreFacts(manifest),
		ReservedFactKinds:       FactKinds(),
		EnforcePlaceholderHosts: true,
	}

	committedJSON, err := os.ReadFile(producerFixturePath)
	if err != nil {
		t.Fatalf("read %s: %v", producerFixturePath, err)
	}
	committedPinBytes, err := os.ReadFile(producerFixturePinPath)
	if err != nil {
		t.Fatalf("read %s: %v", producerFixturePinPath, err)
	}
	var pin conformance.ProducerFixturePin
	if err := json.Unmarshal(committedPinBytes, &pin); err != nil {
		t.Fatalf("decode %s: %v", producerFixturePinPath, err)
	}
	if pin.SchemaVersion != conformance.ProducerFixturePinSchemaVersion {
		t.Fatalf("pin schema_version = %q, want %q", pin.SchemaVersion, conformance.ProducerFixturePinSchemaVersion)
	}
	if pin.FixturePath != producerFixturePath {
		t.Fatalf("pin fixture_path = %q, want %q", pin.FixturePath, producerFixturePath)
	}

	artifact, err := conformance.VerifyProducerFixture(conformance.VerifyProducerFixtureOptions{
		ProducerFixtureOptions: baseOpts,
		Collect:                collect,
		CommittedJSON:          committedJSON,
		CommittedSHA256:        pin.SHA256,
	})
	if err != nil {
		t.Fatalf("VerifyProducerFixture() error = %v", err)
	}

	wantKinds := slices.Clone(FactKinds())
	sort.Strings(wantKinds)
	if !reflect.DeepEqual(artifact.FactKinds, wantKinds) {
		t.Fatalf("emitted fact kinds = %v, want all manifest kinds %v", artifact.FactKinds, wantKinds)
	}
	if pin.FactCount != artifact.FactCount || !reflect.DeepEqual(pin.FactKinds, artifact.FactKinds) {
		t.Fatalf("pin metadata %+v disagrees with artifact (count=%d kinds=%v)", pin, artifact.FactCount, artifact.FactKinds)
	}

	canonicalText := string(artifact.CanonicalJSON)
	for _, secret := range []string{
		bearerPlaceholder, "scrapeuser", "scrapepass", "placeholder-tok",
		"alice@example.test", "pii@example.test", "drop-me@example.test",
		"alert-pii@example.test", "drop-edge@example.test", "secret-rb",
		"do not emit private notes", "secret-note", "secret-internal-host", "secret_metric",
	} {
		if strings.Contains(canonicalText, secret) {
			t.Errorf("canonical fixture leaked sensitive input %q", secret)
		}
	}

	t.Run("mimir_label_discovery", func(t *testing.T) {
		t.Parallel()
		const (
			mimirBearer = "conformance-mimir-bearer"
			mimirTenant = "tenant-conformance-secret"
		)
		mimirServer := conformanceMimirServer(t, mimirBearer, mimirTenant)
		defer mimirServer.Close()
		mimirClient := newConformanceHTTPClient(t, mimirServer, "mimir.example.test")

		mimirClaim := claim
		mimirClaim.Scope = sdk.Scope{ID: "mimir:conformance:tenant", Kind: ScopeKindMetricSource}
		mimirClaim.GenerationID = "prometheus-mimir:conformance:mimir:1"
		mimirCfg := map[string]any{
			"targets": []any{
				map[string]any{
					"provider":       ProviderMimir,
					"scope_id":       mimirClaim.Scope.ID,
					"instance_id":    "mimir-conformance",
					"base_url":       "https://mimir.example.test",
					"token_env":      "CONFORMANCE_MIMIR_TOKEN",
					"tenant_id_env":  "CONFORMANCE_MIMIR_TENANT",
					"resource_limit": 100,
					"enabled":        true,
				},
			},
		}

		mimirArtifact, err := conformance.VerifyProducerFixture(conformance.VerifyProducerFixtureOptions{
			ProducerFixtureOptions: baseOpts,
			Collect: conformanceCollectFn(fixedNow, mimirClient, map[string]string{
				"CONFORMANCE_MIMIR_TOKEN":  mimirBearer,
				"CONFORMANCE_MIMIR_TENANT": mimirTenant,
			}, mimirClaim, contract, mimirCfg),
		})
		if err != nil {
			t.Fatalf("VerifyProducerFixture(mimir) error = %v", err)
		}
		wantMimirKinds := []string{FactKindObservedTarget, FactKindSourceInstance}
		if !reflect.DeepEqual(mimirArtifact.FactKinds, wantMimirKinds) {
			t.Fatalf("mimir fact kinds = %v, want %v", mimirArtifact.FactKinds, wantMimirKinds)
		}
		mimirText := string(mimirArtifact.CanonicalJSON)
		for _, secret := range []string{mimirBearer, mimirTenant} {
			if strings.Contains(mimirText, secret) {
				t.Errorf("mimir canonical fixture leaked sensitive input %q", secret)
			}
		}
	})
}
