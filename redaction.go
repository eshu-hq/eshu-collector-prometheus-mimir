// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"

	"github.com/eshu-hq/eshu-sdk/collector/redact"
)

const (
	maxAnnotationSummaryRunes = 512
	maxPromQLExpressionBytes  = 4096
)

var (
	urlUserinfoPattern = regexp.MustCompile(`[a-zA-Z][a-zA-Z0-9+.-]*://[^\s/@]+@`)
	emailPattern       = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	authHeaderPattern  = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{4,}`)
	kvSecretPattern    = regexp.MustCompile(`(?i)\b(password|passwd|secret|token|api_key|apikey|access_token|authorization)\s*[:=]\s*\S+`)
	tokenPrefixPattern = regexp.MustCompile(`\b(sk-[A-Za-z0-9_\-]{6,}|gh[pousr]_[A-Za-z0-9]{6,}|AKIA[0-9A-Z]{16})\b`)
)

// fingerprint returns the SHA-256 fingerprint for a sensitive value, or ""
// when the value is blank. Fingerprints correlate facts without retaining
// raw secrets, URLs, or label values. It delegates to the SDK redact package
// so every collector shares one fingerprint encoding.
func fingerprint(value string) string {
	return redact.Fingerprint(value)
}

// fingerprintJoined fingerprints values joined with "\x00", or "" when every
// part is blank. All callers pass pre-trimmed parts with at least one
// non-blank value (targetIdentity, fingerprintLabelMap, and normalizeAlert
// each return early on the all-blank shape), which is exactly the domain
// where the SDK encoding agrees with the previous local one.
func fingerprintJoined(values ...string) string {
	return redact.FingerprintJoined(values...)
}

func sortedKeys(values map[string]any) []string {
	if len(values) == 0 {
		return nil
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		if trimmed := strings.TrimSpace(key); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	sort.Strings(keys)
	return keys
}

func setStringSlice(payload map[string]any, key string, values []string) {
	clean := make([]string, 0, len(values))
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			clean = append(clean, trimmed)
		}
	}
	sort.Strings(clean)
	if len(clean) > 0 {
		payload[key] = clean
	}
}

func setURLRedaction(payload map[string]any, field string, value string, redacted bool) {
	if strings.TrimSpace(value) == "" && !redacted {
		return
	}
	payload[field+"_present"] = strings.TrimSpace(value) != ""
	if fp := fingerprint(value); fp != "" {
		payload[field+"_fingerprint"] = fp
	}
	payload[field+"_redacted"] = true
}

func setRedactionState(payload map[string]any) {
	for key, value := range payload {
		if strings.HasSuffix(key, "_redacted") && value == true {
			payload["redaction_state"] = "applied"
			return
		}
		if strings.HasSuffix(key, "_fingerprint") {
			payload["redaction_state"] = "applied"
			return
		}
	}
	payload["redaction_state"] = "none"
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

// sanitizeStrictURL drops userinfo, all query parameters, and fragments,
// returning scheme://host[:port]/path or "" for invalid/relative URLs.
func sanitizeStrictURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.ForceQuery = false
	parsed.Fragment = ""
	return parsed.String()
}

func isAllowedDiscoveryLabel(name string) bool {
	switch name {
	case "job", "namespace", "service", "cluster", "app", "env", "component", "team":
		return true
	default:
		return false
	}
}

func isAllowedRuleLabel(name string) bool {
	switch name {
	case "severity", "service", "namespace", "team", "env", "component":
		return true
	default:
		return false
	}
}

func isAllowedTargetLabel(name string) bool {
	switch name {
	case "job", "namespace", "service", "cluster", "app", "env", "component":
		return true
	default:
		return false
	}
}

func isAllowedAlertLabel(name string) bool {
	switch name {
	case "severity", "service", "namespace", "team", "env", "component", "cluster", "job", "app":
		return true
	default:
		return false
	}
}

func containsSensitivePattern(value string) bool {
	if strings.TrimSpace(value) == "" {
		return false
	}
	return urlUserinfoPattern.MatchString(value) ||
		emailPattern.MatchString(value) ||
		authHeaderPattern.MatchString(value) ||
		kvSecretPattern.MatchString(value) ||
		tokenPrefixPattern.MatchString(value)
}

func sanitizeFreeText(raw string, maxRunes int) (string, bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	cleaned := trimmed
	cleaned = urlUserinfoPattern.ReplaceAllString(cleaned, "<redacted-url>://")
	cleaned = authHeaderPattern.ReplaceAllString(cleaned, "$1 <redacted>")
	cleaned = kvSecretPattern.ReplaceAllString(cleaned, "$1=<redacted>")
	cleaned = tokenPrefixPattern.ReplaceAllString(cleaned, "<redacted>")
	cleaned = emailPattern.ReplaceAllString(cleaned, "<redacted-email>")
	redacted := cleaned != trimmed
	if maxRunes > 0 {
		runes := []rune(cleaned)
		if len(runes) > maxRunes {
			cleaned = string(runes[:maxRunes])
			redacted = true
		}
	}
	return cleaned, redacted
}

func rawMapString(raw map[string]any, key string) string {
	if len(raw) == 0 {
		return ""
	}
	val, ok := raw[key]
	if !ok || val == nil {
		return ""
	}
	if s, ok := val.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprint(val))
}

func filterAllowlistedLabels(raw map[string]any, allow func(string) bool) (map[string]string, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	out := map[string]string{}
	redacted := false
	for k := range raw {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		val := rawMapString(raw, k)
		if val == "" {
			continue
		}
		if !allow(key) || containsSensitivePattern(val) {
			redacted = true
			continue
		}
		out[key] = val
	}
	if len(out) == 0 {
		return nil, redacted
	}
	return out, redacted
}

func filterAllowlistedAnnotations(raw map[string]any) (map[string]string, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	out := map[string]string{}
	redacted := false
	for k := range raw {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		val := rawMapString(raw, k)
		if val == "" {
			continue
		}
		switch key {
		case "summary":
			cleaned, changed := sanitizeFreeText(val, maxAnnotationSummaryRunes)
			if changed {
				redacted = true
			}
			if cleaned != "" {
				out[key] = cleaned
			}
		case "runbook_url":
			cleaned := sanitizeStrictURL(val)
			if cleaned != val {
				redacted = true
			}
			if cleaned != "" {
				out[key] = cleaned
			}
		default:
			redacted = true
		}
	}
	if len(out) == 0 {
		return nil, redacted
	}
	return out, redacted
}

func fingerprintLabelMap(raw map[string]any) string {
	if len(raw) == 0 {
		return ""
	}
	keys := make([]string, 0, len(raw))
	for k := range raw {
		if trimmed := strings.TrimSpace(k); trimmed != "" {
			keys = append(keys, trimmed)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+rawMapString(raw, k))
	}
	return fingerprintJoined(parts...)
}
