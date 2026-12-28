// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	defaultServiceGraphWindow = 5 * time.Minute
	maxServiceGraphWindow     = 24 * time.Hour
)

// activationTargetJSON is the operator shape for one metric target. Secrets
// travel by env reference, never inline.
type activationTargetJSON struct {
	Provider            string   `json:"provider"`
	ScopeID             string   `json:"scope_id"`
	InstanceID          string   `json:"instance_id"`
	BaseURL             string   `json:"base_url"`
	PathPrefix          string   `json:"path_prefix"`
	TokenEnv            string   `json:"token_env"`
	TenantID            string   `json:"tenant_id"`
	TenantIDEnv         string   `json:"tenant_id_env"`
	ResourceLimit       int      `json:"resource_limit"`
	StaleAfter          string   `json:"stale_after"`
	Enabled             *bool    `json:"enabled"`
	DeclaredIDs         []string `json:"declared_ids"`
	ObservedOnlyHint    bool     `json:"observed_only_hint"`
	DiscoveryLabels     []string `json:"discovery_labels"`
	CollectServiceGraph bool     `json:"collect_service_graph"`
	ServiceGraphWindow  string   `json:"service_graph_window"`
}

// ErrScopeNotConfigured reports that a claim names a scope not present in the
// enabled activation targets.
var ErrScopeNotConfigured = errors.New("is not configured")

// Settings is the validated per-claim configuration.
type Settings struct {
	Targets []TargetConfig
}

// ParseSettings validates the activation config for the claimed scope.
// getenv resolves credential environment variables the config names. Unknown
// keys fail closed so a misspelled limit cannot be silently ignored. The
// top-level provider/scope_id envelope keys are the one exception: every
// activation carries them (the host addresses the claim by scope), so they
// are accepted and the per-target claim-scope check below stays the gate.
func ParseSettings(raw map[string]any, claimScopeID string, getenv func(string) string) (Settings, error) {
	var decoded struct {
		Provider string                 `json:"provider"`
		ScopeID  string                 `json:"scope_id"`
		Targets  []activationTargetJSON `json:"targets"`
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return Settings{}, configErrorf("prometheus/mimir collector config is not JSON serializable")
	}
	decoder := json.NewDecoder(bytes.NewReader(encoded))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&decoded); err != nil {
		return Settings{}, ConfigError{msg: "decode prometheus/mimir collector config: " + decodeReason(err), err: err}
	}
	if len(decoded.Targets) == 0 {
		return Settings{}, configErrorf("prometheus/mimir collector requires at least one target")
	}
	targets := make([]TargetConfig, 0, len(decoded.Targets))
	seen := map[string]struct{}{}
	for i, item := range decoded.Targets {
		mapped, err := mapActivationTarget(item, getenv)
		if err != nil {
			return Settings{}, configErrorf("targets[%d]: %w", i, err)
		}
		// Mirror in-tree NewClaimedSource: disabled targets are dropped
		// before client construction, so a disabled scope is never
		// contacted and its claim fails like an unconfigured scope.
		if !mapped.Enabled {
			continue
		}
		if _, dup := seen[mapped.ScopeID]; dup {
			return Settings{}, configErrorf("duplicate metric target scope_id %q", mapped.ScopeID)
		}
		seen[mapped.ScopeID] = struct{}{}
		targets = append(targets, mapped)
	}
	if len(targets) == 0 {
		return Settings{}, configErrorf("prometheus/mimir collector requires at least one enabled target")
	}
	if strings.TrimSpace(claimScopeID) != "" {
		found := false
		for _, target := range targets {
			if target.ScopeID == strings.TrimSpace(claimScopeID) {
				found = true
				break
			}
		}
		if !found {
			return Settings{}, configErrorf("claim scope %q %w", strings.TrimSpace(claimScopeID), ErrScopeNotConfigured)
		}
	}
	return Settings{Targets: targets}, nil
}

func mapActivationTarget(item activationTargetJSON, getenv func(string) string) (TargetConfig, error) {
	token, err := optionalEnvValue(item.TokenEnv, getenv, "token_env")
	if err != nil {
		return TargetConfig{}, err
	}
	tenantID, err := optionalEnvOverride(item.TenantID, item.TenantIDEnv, getenv, "tenant_id_env")
	if err != nil {
		return TargetConfig{}, err
	}
	staleAfter, err := parseOptionalDuration(item.StaleAfter, "stale_after")
	if err != nil {
		return TargetConfig{}, err
	}
	sgWindow, err := parseOptionalDuration(item.ServiceGraphWindow, "service_graph_window")
	if err != nil {
		return TargetConfig{}, err
	}
	enabled := true
	if item.Enabled != nil {
		enabled = *item.Enabled
	}
	target := TargetConfig{
		Provider:            strings.TrimSpace(item.Provider),
		ScopeID:             strings.TrimSpace(item.ScopeID),
		InstanceID:          strings.TrimSpace(item.InstanceID),
		BaseURL:             strings.TrimRight(strings.TrimSpace(item.BaseURL), "/"),
		PathPrefix:          strings.TrimSpace(item.PathPrefix),
		Token:               token,
		TenantID:            tenantID,
		ResourceLimit:       item.ResourceLimit,
		StaleAfter:          staleAfter,
		Enabled:             enabled,
		DeclaredIDs:         stringSet(item.DeclaredIDs),
		ObservedOnlyHint:    item.ObservedOnlyHint,
		DiscoveryLabels:     item.DiscoveryLabels,
		CollectServiceGraph: item.CollectServiceGraph,
		ServiceGraphWindow:  sgWindow,
	}
	return validateTarget(target)
}

func validateTarget(target TargetConfig) (TargetConfig, error) {
	target.Provider = normalizedProvider(target.Provider)
	if target.Provider != ProviderPrometheus && target.Provider != ProviderMimir {
		return TargetConfig{}, fmt.Errorf("provider must be %q or %q", ProviderPrometheus, ProviderMimir)
	}
	target.ScopeID = strings.TrimSpace(target.ScopeID)
	target.InstanceID = strings.TrimSpace(target.InstanceID)
	target.BaseURL = strings.TrimRight(strings.TrimSpace(target.BaseURL), "/")
	target.PathPrefix = "/" + strings.Trim(strings.TrimSpace(target.PathPrefix), "/")
	if target.PathPrefix == "/" {
		target.PathPrefix = ""
	}
	target.Token = strings.TrimSpace(target.Token)
	target.TenantID = strings.TrimSpace(target.TenantID)
	if target.ScopeID == "" {
		return TargetConfig{}, fmt.Errorf("scope_id is required")
	}
	if target.InstanceID == "" {
		return TargetConfig{}, fmt.Errorf("instance_id is required")
	}
	if target.BaseURL == "" {
		return TargetConfig{}, fmt.Errorf("base_url is required")
	}
	if target.ResourceLimit < 0 || target.ResourceLimit > maxResourceLimit {
		return TargetConfig{}, fmt.Errorf("resource_limit must be between 0 and %d", maxResourceLimit)
	}
	if target.ResourceLimit == 0 {
		target.ResourceLimit = defaultResourceLimit
	}
	if target.ServiceGraphWindow < 0 || target.ServiceGraphWindow > maxServiceGraphWindow {
		return TargetConfig{}, fmt.Errorf("service_graph_window must be between 0 and %s", maxServiceGraphWindow)
	}
	if target.ServiceGraphWindow > 0 && target.ServiceGraphWindow < time.Second {
		return TargetConfig{}, fmt.Errorf("service_graph_window must be at least 1s when set")
	}
	discoveryLabels, err := validateDiscoveryLabels(target.DiscoveryLabels)
	if err != nil {
		return TargetConfig{}, err
	}
	target.DiscoveryLabels = discoveryLabels
	return target, nil
}

func validateDiscoveryLabels(raw []string) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(raw))
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		name := strings.TrimSpace(entry)
		if name == "" {
			continue
		}
		if !isAllowedDiscoveryLabel(name) {
			return nil, fmt.Errorf("discovery_labels contains unsupported label %q", name)
		}
		if _, dup := seen[name]; dup {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	sort.Strings(out)
	return out, nil
}

func (t TargetConfig) effectiveDiscoveryLabels() []string {
	if len(t.DiscoveryLabels) > 0 {
		return t.DiscoveryLabels
	}
	return []string{"cluster", "job", "namespace", "service"}
}

func (t TargetConfig) effectiveServiceGraphWindow() time.Duration {
	if t.ServiceGraphWindow > 0 {
		return t.ServiceGraphWindow
	}
	return defaultServiceGraphWindow
}

func optionalEnvValue(envName string, getenv func(string) string, field string) (string, error) {
	envName = strings.TrimSpace(envName)
	if envName == "" {
		return "", nil
	}
	if getenv == nil {
		return "", fmt.Errorf("%s %s did not resolve a value", field, envName)
	}
	value := strings.TrimSpace(getenv(envName))
	if value == "" {
		return "", fmt.Errorf("%s %s did not resolve a value", field, envName)
	}
	return value, nil
}

func optionalEnvOverride(raw string, envName string, getenv func(string) string, field string) (string, error) {
	envName = strings.TrimSpace(envName)
	if envName == "" {
		return strings.TrimSpace(raw), nil
	}
	if getenv == nil {
		return "", fmt.Errorf("%s %s did not resolve a value", field, envName)
	}
	value := strings.TrimSpace(getenv(envName))
	if value == "" {
		return "", fmt.Errorf("%s %s did not resolve a value", field, envName)
	}
	return value, nil
}

func parseOptionalDuration(raw string, field string) (time.Duration, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, nil
	}
	value, err := time.ParseDuration(trimmed)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", field, err)
	}
	return value, nil
}

func stringSet(values []string) map[string]struct{} {
	out := make(map[string]struct{}, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			out[trimmed] = struct{}{}
		}
	}
	return out
}

// ConfigError reports an invalid activation config. Its text names config
// keys only and never carries a resolved secret.
type ConfigError struct {
	msg   string
	class string
	err   error
}

// Unwrap returns the underlying cause, when the rejection has one.
func (e ConfigError) Unwrap() error { return e.err }

// Error returns the bounded configuration failure text.
func (e ConfigError) Error() string { return e.msg }

// FailureClass returns the bounded status class for this rejection.
func (e ConfigError) FailureClass() string {
	if e.class != "" {
		return e.class
	}
	return FailureInvalidConfig
}

// configErrorf builds a ConfigError from a format that may use one %w; the
// wrapped cause stays on the chain for errors.Is and errors.As.
func configErrorf(format string, args ...any) error {
	wrapped := fmt.Errorf(format, args...)
	return ConfigError{msg: wrapped.Error(), err: errors.Unwrap(wrapped)}
}

// decodeFailure reports a JSON decode failure by its redacted reason while
// keeping the decoder error on the chain, so errors.As still reaches
// *json.SyntaxError or *json.UnmarshalTypeError without the message quoting
// input.
func decodeFailure(prefix string, err error) error {
	return redactedError{msg: prefix + ": " + decodeReason(err), err: err}
}

// redactedError carries a message that never quotes untrusted input and keeps
// the underlying cause for errors.Is and errors.As.
type redactedError struct {
	msg string
	err error
}

// Error returns the redacted message.
func (e redactedError) Error() string { return e.msg }

// Unwrap returns the underlying cause.
func (e redactedError) Unwrap() error { return e.err }

func decodeReason(err error) string {
	var typeErr *json.UnmarshalTypeError
	switch {
	case errors.As(err, &typeErr):
		return "field " + typeErr.Field + " has the wrong type"
	case strings.HasPrefix(err.Error(), "json: unknown field"):
		return "unknown field"
	default:
		return "invalid JSON"
	}
}
