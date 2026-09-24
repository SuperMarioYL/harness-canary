// Package scan implements the generic half of the canary-recall protocol:
// matching canary marker ids against transcript text. It knows nothing about
// harnesses — the adapters own where transcript text lives and how it is
// chunked into references; scan owns what a recall hit means.
package scan

import (
	"bytes"

	"github.com/SuperMarioYL/harness-canary/internal/canary"
)

// Chunk is one unit of transcript text together with the reference a verdict
// cites as evidence. The reference format is adapter-owned, e.g. a JSONL line
// ("~/.codex/sessions/2026/09/24/rollout-x.jsonl:42") or a SQLite row
// ("~/.zcode/cli/db/db.sqlite#part/9001").
type Chunk struct {
	Ref  string
	Data []byte
}

// Evidence is one marker-recall hit: Marker was found in the transcript text
// referenced by Ref.
type Evidence struct {
	Marker string
	Ref    string
}

// ValidMarker reports whether s is a well-formed canary marker id. It is the
// single gate for marker inputs across the protocol.
func ValidMarker(s string) bool {
	return canary.MarkerPattern.MatchString(s)
}

// Needles returns the well-formed markers as search needles, dropping
// malformed entries. Callers that stream many chunks (JSONL line scanning)
// can validate once here and then plain bytes.Contains per chunk.
func Needles(markers []string) [][]byte {
	var needles [][]byte
	for _, m := range markers {
		if ValidMarker(m) {
			needles = append(needles, []byte(m))
		}
	}
	return needles
}

// Chunks reports one Evidence for every (chunk, marker) pair where the marker
// occurs in the chunk text. Markers that are not well-formed canary marker
// ids are ignored, so callers can pass probe expectations straight through
// without pre-validation; matching itself is a plain substring search for the
// exact marker string — the pattern is only used to validate inputs, never
// to match, so markers from unrelated runs can never produce a hit.
func Chunks(chunks []Chunk, markers []string) []Evidence {
	needles := Needles(markers)
	if len(needles) == 0 || len(chunks) == 0 {
		return nil
	}
	var evs []Evidence
	for _, ch := range chunks {
		if len(ch.Data) == 0 {
			continue
		}
		for _, m := range needles {
			if bytes.Contains(ch.Data, m) {
				evs = append(evs, Evidence{Marker: string(m), Ref: ch.Ref})
			}
		}
	}
	return evs
}
