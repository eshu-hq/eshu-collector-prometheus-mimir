// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package collector

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/eshu-hq/eshu-sdk/collector/conformance"
)

const (
	manifestComponentID    = "dev.eshu.collector.prometheus-mimir"
	manifestCompatibleCore = ">=0.1.1 <0.2.0"
	manifestImagePrefix    = "ghcr.io/eshu-hq/eshu-collector-prometheus-mimir@"
	manifestMetricsPrefix  = "eshu_dp_prometheus_mimir_"
	// manifestReducerPhase is the reducer domain core's fact-kind registry
	// assigns to every observability.* kind. Core conformance requires the
	// manifest to declare exactly the phases its authorized kinds feed.
	manifestReducerPhase = "observability_coverage_correlation"
)

var (
	manifestVersionPattern = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)
	manifestDigestPattern  = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
)

// trustedCoreFacts builds the authorization snapshot core derives for this
// component: every emitted kind is core-owned, granted to this collector kind
// at schema 1.0.0, and consumed by the observability reducer domain. Phases
// come from the test constant, never from the manifest under test.
func trustedCoreFacts(manifest conformance.Manifest) *conformance.CoreFactContext {
	trusted := &conformance.CoreFactContext{
		ComponentID:      ComponentID,
		ComponentVersion: manifest.Metadata.Version,
	}
	for _, kind := range FactKinds() {
		trusted.Facts = append(trusted.Facts, conformance.CoreFactAuthorization{
			Kind: kind,
			Emissions: []conformance.CoreFactEmission{{
				CollectorKind:  CollectorKind,
				SchemaVersions: []string{SchemaVersion},
			}},
			ReducerPhases:    []string{manifestReducerPhase},
			PayloadSchemaRef: kind,
		})
	}
	return trusted
}

// TestManifestRegistryContract pins the fields a component registry reads
// before it admits this collector: identity, version, supported core range,
// emitted facts with their payload schemas, reducer phases, and telemetry.
func TestManifestRegistryContract(t *testing.T) {
	t.Parallel()

	manifest := loadConformanceManifest(t)
	for _, field := range []struct{ name, got, want string }{
		{"apiVersion", manifest.APIVersion, "eshu.dev/v1alpha1"},
		{"kind", manifest.Kind, "ComponentPackage"},
		{"metadata.id", manifest.Metadata.ID, manifestComponentID},
		{"metadata.version", manifest.Metadata.Version, GrantVersion},
		{"spec.compatibleCore", manifest.Spec.CompatibleCore, manifestCompatibleCore},
		{"spec.telemetry.metricsPrefix", manifest.Spec.Telemetry.MetricsPrefix, manifestMetricsPrefix},
	} {
		if field.got != field.want {
			t.Errorf("%s = %q, want %q", field.name, field.got, field.want)
		}
	}
	if !manifestVersionPattern.MatchString(manifest.Metadata.Version) {
		t.Errorf("metadata.version = %q, want MAJOR.MINOR.PATCH[-prerelease]", manifest.Metadata.Version)
	}

	kinds := make([]string, 0, len(manifest.Spec.EmittedFacts))
	for _, fact := range manifest.Spec.EmittedFacts {
		kinds = append(kinds, fact.Kind)
		if fact.PayloadSchemaRef != fact.Kind {
			t.Errorf("%s payloadSchemaRef = %q, want the kind itself", fact.Kind, fact.PayloadSchemaRef)
		}
	}
	slices.Sort(kinds)
	wantKinds := slices.Sorted(slices.Values(FactKinds()))
	if !slices.Equal(kinds, wantKinds) {
		t.Errorf("spec.emittedFacts kinds = %v, want %v", kinds, wantKinds)
	}

	if got, want := manifest.Spec.ConsumerContracts.Reducer.Phases, []string{manifestReducerPhase}; !slices.Equal(got, want) {
		t.Errorf("spec.consumerContracts.reducer.phases = %v, want %v", got, want)
	}
}

// TestManifestArtifactsAreDigestPinned requires every artifact to name this
// component's own image by full lowercase sha256 digest, never by tag.
func TestManifestArtifactsAreDigestPinned(t *testing.T) {
	t.Parallel()

	artifacts := loadConformanceManifest(t).Spec.Artifacts
	if len(artifacts) == 0 {
		t.Fatal("manifest declares no artifacts")
	}
	for _, artifact := range artifacts {
		if artifact.Platform != "linux/amd64" {
			t.Errorf("artifact platform = %q, want linux/amd64", artifact.Platform)
		}
		if !strings.HasPrefix(artifact.Image, manifestImagePrefix) || !manifestDigestPattern.MatchString(artifact.Image) {
			t.Errorf("artifact image %q, want %ssha256:<64 lowercase hex digits>", artifact.Image, manifestImagePrefix)
		}
		if strings.HasSuffix(artifact.Image, "@sha256:"+strings.Repeat("0", 64)) {
			t.Errorf("artifact image %q still carries the all-zero placeholder digest", artifact.Image)
		}
	}

	hex := strings.Repeat("a1", 32)
	for image, want := range map[string]bool{
		manifestImagePrefix + "sha256:" + hex:                    true,
		manifestImagePrefix + "sha256:" + hex[:63]:               false,
		manifestImagePrefix + "sha256:" + hex + "0":              false,
		manifestImagePrefix + "sha256:" + strings.ToUpper(hex):   false,
		"ghcr.io/eshu-hq/eshu-collector-prometheus-mimir:latest": false,
	} {
		if got := manifestDigestPattern.MatchString(image); got != want {
			t.Errorf("digest pattern match for %q = %t, want %t", image, got, want)
		}
	}
}
