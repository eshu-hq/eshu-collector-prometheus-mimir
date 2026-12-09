// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	observabilityv1 "github.com/eshu-hq/eshu-sdk/factschema/observability/v1"
)

type promqlAnalysis struct {
	Expression        string
	ReferencedMetrics []string
	ReferencedLabels  []observabilityv1.LabelValueSet
	Redacted          bool
}

// analyzePromQL parses a PromQL expression to produce a sanitized expression
// (redacting non-allowlisted label matcher values, comments, and embedded
// credentials), extracted metric names, and allowlisted structural label
// matcher values.
func analyzePromQL(raw string) promqlAnalysis {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return promqlAnalysis{}
	}

	var (
		out                 strings.Builder
		metrics             = map[string]struct{}{}
		refLabels           = map[string]map[string]struct{}{}
		redacted            bool
		inBraces            bool
		currentLabel        string
		currentOp           string
		pendingModifierList bool
		modifierDepth       int
		bracketDepth        int
	)

	n := len(trimmed)
	for i := 0; i < n; {
		ch := trimmed[i]

		// Strip PromQL comments (# ... \n).
		if ch == '#' {
			end := i + 1
			for end < n && trimmed[end] != '\n' {
				end++
			}
			if strings.TrimSpace(trimmed[i+1:end]) != "" {
				redacted = true
			}
			i = end
			continue
		}

		// String literals: "...", '...', `...`.
		if ch == '"' || ch == '\'' || ch == '`' {
			end := scanPromQLString(trimmed, i)
			lit := trimmed[i:end]
			unquoted := unquotePromQLString(lit)
			i = end

			if inBraces {
				if currentOp != "" {
					if currentLabel == "" {
						out.WriteString(`"<redacted>"`)
						redacted = true
					} else if currentLabel == "__name__" && !containsSensitivePattern(unquoted) {
						extractNameMetricRefs(currentOp, unquoted, metrics)
						out.WriteString(lit)
					} else if isSafePromQLLabel(currentLabel) && !containsSensitivePattern(unquoted) {
						out.WriteString(lit)
						if isReferencedLabelAllowlisted(currentLabel) && (currentOp == "=" || currentOp == "=~") {
							addReferencedLabelMatches(refLabels, currentLabel, currentOp, unquoted)
						}
					} else {
						out.WriteString(`"<redacted>"`)
						redacted = true
					}
					currentLabel = ""
					currentOp = ""
					continue
				}
				if currentLabel == "" {
					currentLabel = unquoted
				}
			}

			if containsSensitivePattern(unquoted) {
				out.WriteString(`"<redacted>"`)
				redacted = true
			} else {
				out.WriteString(lit)
			}
			continue
		}

		// Braces delimit label matcher blocks.
		if ch == '{' {
			inBraces = true
			currentLabel = ""
			currentOp = ""
			pendingModifierList = false
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == '}' {
			inBraces = false
			currentLabel = ""
			currentOp = ""
			out.WriteByte(ch)
			i++
			continue
		}

		// Track [...] range/subquery bracket depth (outside strings/braces).
		if !inBraces {
			if ch == '[' {
				bracketDepth++
				pendingModifierList = false
				out.WriteByte(ch)
				i++
				continue
			}
			if ch == ']' {
				if bracketDepth > 0 {
					bracketDepth--
				}
				pendingModifierList = false
				out.WriteByte(ch)
				i++
				continue
			}
		}

		// Track grouping/matching modifier parenthesized label lists:
		// by (...), without (...), on (...), ignoring (...), group_left (...), group_right (...).
		if ch == '(' {
			if pendingModifierList {
				modifierDepth = 1
				pendingModifierList = false
			} else if modifierDepth > 0 {
				modifierDepth++
			}
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == ')' {
			if modifierDepth > 0 {
				modifierDepth--
			}
			out.WriteByte(ch)
			i++
			continue
		}

		// Inside braces, capture matcher operators (=, !=, =~, !~).
		if inBraces {
			if ch == ',' {
				currentLabel = ""
				currentOp = ""
				out.WriteByte(ch)
				i++
				continue
			}
			if (ch == '=' || ch == '!') && i+1 < n && (trimmed[i+1] == '~' || trimmed[i+1] == '=') {
				op := trimmed[i : i+2]
				if op == "=~" || op == "!~" || op == "!=" {
					currentOp = op
				}
				out.WriteString(op)
				i += 2
				continue
			}
			if ch == '=' {
				currentOp = "="
				out.WriteByte(ch)
				i++
				continue
			}
		}

		// Skip numbers and durations (e.g. 0.99, 5m, 1h30m, 1e-5).
		if isDigit(ch) {
			end := scanPromQLNumberOrDuration(trimmed, i)
			out.WriteString(trimmed[i:end])
			i = end
			continue
		}

		// Identifiers and metric names (PromQL allows colons in metric names).
		if isIdentStart(ch) {
			end := i + 1
			for end < n && isIdentPart(trimmed[end]) {
				end++
			}
			ident := trimmed[i:end]
			out.WriteString(ident)
			i = end

			if inBraces {
				if currentLabel == "" {
					currentLabel = ident
				}
				continue
			}
			if modifierDepth > 0 || bracketDepth > 0 {
				continue
			}

			lower := strings.ToLower(ident)
			if isPromQLModifierKeyword(lower) {
				pendingModifierList = true
				continue
			}
			pendingModifierList = false

			if nextNonSpaceByte(trimmed, end) == '(' {
				continue
			}
			if isPromQLKeywordOrFunc(lower) {
				continue
			}
			metrics[ident] = struct{}{}
			continue
		}

		if !isSpace(ch) {
			pendingModifierList = false
		}
		out.WriteByte(ch)
		i++
	}

	expr := strings.TrimSpace(out.String())
	if len(expr) > maxPromQLExpressionBytes {
		expr = strings.TrimSpace(truncateUTF8Bytes(expr, maxPromQLExpressionBytes))
		redacted = true
	}

	return promqlAnalysis{
		Expression:        expr,
		ReferencedMetrics: sortedSetKeys(metrics),
		ReferencedLabels:  buildLabelValueSets(refLabels),
		Redacted:          redacted,
	}
}

func truncateUTF8Bytes(s string, maxBytes int) string {
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func scanPromQLString(s string, start int) int {
	quote := s[start]
	n := len(s)
	i := start + 1
	if quote == '`' {
		for i < n && s[i] != '`' {
			i++
		}
		if i < n {
			return i + 1
		}
		return n
	}
	for i < n {
		if s[i] == '\\' && i+1 < n {
			i += 2
			continue
		}
		if s[i] == quote {
			return i + 1
		}
		i++
	}
	return n
}

func unquotePromQLString(lit string) string {
	if len(lit) < 2 {
		return lit
	}
	if lit[0] == '"' && lit[len(lit)-1] == '"' {
		if unq, err := strconv.Unquote(lit); err == nil {
			return unq
		}
	}
	return lit[1 : len(lit)-1]
}

func scanPromQLNumberOrDuration(s string, start int) int {
	n := len(s)
	i := start
	for i < n {
		c := s[i]
		if isDigit(c) || c == '.' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			i++
			continue
		}
		if (c == '+' || c == '-') && i > start && (s[i-1] == 'e' || s[i-1] == 'E') {
			i++
			continue
		}
		break
	}
	return i
}

func nextNonSpaceByte(s string, pos int) byte {
	for pos < len(s) && isSpace(s[pos]) {
		pos++
	}
	if pos < len(s) {
		return s[pos]
	}
	return 0
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }
func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }
func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_' || b == ':'
}
func isIdentPart(b byte) bool { return isIdentStart(b) || isDigit(b) }

func isSafePromQLLabel(name string) bool {
	switch name {
	case "job", "namespace", "service", "cluster", "app", "env", "environment",
		"component", "team", "tier", "region", "zone", "deployment", "container",
		"statefulset", "daemonset", "service_name", "service_namespace",
		"client", "server", "client_namespace", "server_namespace", "connection_type",
		"severity", "status", "status_code", "code", "method", "http_method",
		"http_status_code", "grpc_code", "le", "quantile", "verb", "resource",
		"kind", "phase", "reason", "state", "type", "mode", "operation",
		"handler", "route", "queue", "topic", "result", "outcome", "error",
		"failed", "alertname", "alertstate", "exported_job", "exported_namespace",
		"exported_service", "kube_namespace", "kubernetes_namespace", "kubernetes_name":
		return true
	default:
		return false
	}
}

func isReferencedLabelAllowlisted(name string) bool {
	switch name {
	case "job", "namespace", "service", "cluster", "app", "env", "component", "team", "severity":
		return true
	default:
		return false
	}
}

func extractNameMetricRefs(op string, value string, metrics map[string]struct{}) {
	switch op {
	case "=":
		if isValidMetricIdentifier(value) {
			metrics[value] = struct{}{}
		}
	case "=~":
		for _, part := range splitSimpleAlternation(value) {
			if isValidMetricIdentifier(part) {
				metrics[part] = struct{}{}
			}
		}
	}
}

func addReferencedLabelMatches(dst map[string]map[string]struct{}, name, op, value string) {
	var vals []string
	if op == "=" {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			vals = []string{trimmed}
		}
	} else {
		vals = splitSimpleAlternation(value)
	}
	if len(vals) == 0 {
		return
	}
	bucket, ok := dst[name]
	if !ok {
		bucket = map[string]struct{}{}
		dst[name] = bucket
	}
	for _, v := range vals {
		bucket[v] = struct{}{}
	}
}

func splitSimpleAlternation(pattern string) []string {
	cleaned := strings.TrimPrefix(strings.TrimSuffix(strings.TrimSpace(pattern), "$"), "^")
	if cleaned == "" || strings.ContainsAny(cleaned, `.*+?()[]{}\`) {
		return nil
	}
	parts := strings.Split(cleaned, "|")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func isValidMetricIdentifier(s string) bool {
	if s == "" || !isIdentStart(s[0]) {
		return false
	}
	for i := 1; i < len(s); i++ {
		if !isIdentPart(s[i]) {
			return false
		}
	}
	return true
}

func isPromQLModifierKeyword(lower string) bool {
	switch lower {
	case "by", "without", "on", "ignoring", "group_left", "group_right":
		return true
	default:
		return false
	}
}

func isPromQLKeywordOrFunc(lower string) bool {
	switch lower {
	case "and", "or", "unless", "by", "without", "on", "ignoring",
		"group_left", "group_right", "bool", "offset", "atan2",
		"sum", "avg", "count", "min", "max", "group", "stddev", "stdvar",
		"topk", "bottomk", "count_values", "quantile", "limitk", "limit_ratio",
		"inf", "nan", "true", "false":
		return true
	default:
		return false
	}
}

func sortedSetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func buildLabelValueSets(src map[string]map[string]struct{}) []observabilityv1.LabelValueSet {
	if len(src) == 0 {
		return nil
	}
	names := make([]string, 0, len(src))
	for name := range src {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]observabilityv1.LabelValueSet, 0, len(names))
	for _, name := range names {
		vals := sortedSetKeys(src[name])
		if len(vals) == 0 {
			continue
		}
		out = append(out, observabilityv1.LabelValueSet{Name: name, Values: vals})
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
