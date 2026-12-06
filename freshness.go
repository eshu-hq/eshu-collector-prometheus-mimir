// SPDX-License-Identifier: MIT
// Copyright (c) 2026 eshu-hq

package collector

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	sdk "github.com/eshu-hq/eshu-sdk/collector"
)

const freshnessHintDomain = "prometheus_mimir.observed_metadata.freshness.v1"

// factsFreshnessHint computes a deterministic SHA-256 content digest over the
// sorted emitted facts so identical Prometheus/Mimir observations yield the
// same FreshnessHint across runs regardless of provider emission order,
// per-run wall-clock timestamps, or per-run generation IDs. It returns ""
// when no facts were emitted.
func factsFreshnessHint(facts []sdk.Fact) string {
	if len(facts) == 0 {
		return ""
	}
	encoded := make([]string, len(facts))
	for i, fact := range facts {
		encoded[i] = canonicalFreshnessFact(fact)
	}
	slices.Sort(encoded)

	hasher := sha256.New()
	writeLengthPrefixed(hasher, freshnessHintDomain)
	var countBuf [8]byte
	binary.BigEndian.PutUint64(countBuf[:], uint64(len(encoded)))
	_, _ = hasher.Write(countBuf[:])
	for _, entry := range encoded {
		writeLengthPrefixed(hasher, entry)
	}
	return "sha256:" + hex.EncodeToString(hasher.Sum(nil))
}

func canonicalFreshnessFact(fact sdk.Fact) string {
	genID := strings.TrimSpace(fact.SourceRef.GenerationID)
	if genID == "" {
		if raw, ok := fact.Payload["generation_id"].(string); ok {
			genID = strings.TrimSpace(raw)
		}
	}

	var buf bytes.Buffer
	writeLengthPrefixed(&buf, fact.Kind)
	writeLengthPrefixed(&buf, fact.SchemaVersion)
	writeLengthPrefixed(&buf, normalizedFreshnessStableKey(fact.Kind, fact.StableKey, genID))
	writeLengthPrefixed(&buf, string(fact.SourceConfidence))
	if fact.Tombstone {
		buf.WriteByte(1)
	} else {
		buf.WriteByte(0)
	}
	writeLengthPrefixed(&buf, fact.SourceRef.SourceSystem)
	writeLengthPrefixed(&buf, fact.SourceRef.ScopeID)
	writeLengthPrefixed(&buf, fact.SourceRef.URI)
	writeLengthPrefixed(&buf, fact.SourceRef.RecordID)

	redactions := slices.Clone(fact.Redactions)
	slices.SortFunc(redactions, func(a, b sdk.Redaction) int {
		if c := cmp.Compare(a.Field, b.Field); c != 0 {
			return c
		}
		return cmp.Compare(a.Reason, b.Reason)
	})
	var countBuf [8]byte
	binary.BigEndian.PutUint64(countBuf[:], uint64(len(redactions)))
	buf.Write(countBuf[:])
	for _, r := range redactions {
		writeLengthPrefixed(&buf, r.Field)
		writeLengthPrefixed(&buf, r.Reason)
	}

	writeLengthPrefixedBytes(&buf, canonicalFreshnessPayload(fact.Payload))
	return buf.String()
}

func normalizedFreshnessStableKey(kind, stableKey, generationID string) string {
	if generationID != "" {
		prefix := kind + ":" + generationID + ":"
		if rest, ok := strings.CutPrefix(stableKey, prefix); ok {
			return kind + "::" + rest
		}
	}
	return stableKey
}

func canonicalFreshnessPayload(payload map[string]any) []byte {
	if len(payload) == 0 {
		return []byte("{}")
	}
	clean := make(map[string]any, len(payload))
	for key, value := range payload {
		if key == "observed_at" || key == "generation_id" {
			continue
		}
		clean[key] = value
	}
	encoded, err := json.Marshal(clean)
	if err != nil {
		return fmt.Appendf(nil, "%#v", clean)
	}
	return encoded
}

func writeLengthPrefixed(w io.Writer, value string) {
	writeLengthPrefixedBytes(w, []byte(value))
}

func writeLengthPrefixedBytes(w io.Writer, value []byte) {
	var length [8]byte
	binary.BigEndian.PutUint64(length[:], uint64(len(value)))
	_, _ = w.Write(length[:])
	_, _ = w.Write(value)
}
