package scan

import (
	"testing"

	"github.com/SuperMarioYL/harness-canary/internal/canary"
)

func TestChunksFindsMarkersWithRefs(t *testing.T) {
	m1, err := canary.NewMarkerID()
	if err != nil {
		t.Fatal(err)
	}
	m2, err := canary.NewMarkerID()
	if err != nil {
		t.Fatal(err)
	}
	chunks := []Chunk{
		{Ref: "rollout.jsonl:1", Data: []byte(`{"role":"user","content":"How many Go files?"}`)},
		{Ref: "rollout.jsonl:2", Data: []byte(`{"role":"assistant","content":"` + m1 + ` 3 files"}`)},
		{Ref: "rollout.jsonl:3", Data: []byte(`{"text":"also ` + m1 + ` and ` + m2 + `"}`)},
	}
	got := Chunks(chunks, []string{m1, m2})
	want := []Evidence{
		{Marker: m1, Ref: "rollout.jsonl:2"},
		{Marker: m1, Ref: "rollout.jsonl:3"},
		{Marker: m2, Ref: "rollout.jsonl:3"},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d evidence items, want %d: %+v", len(got), len(want), got)
	}
	for i, ev := range got {
		if ev != want[i] {
			t.Errorf("evidence[%d] = %+v, want %+v", i, ev, want[i])
		}
	}
}

func TestChunksIgnoresInvalidMarkers(t *testing.T) {
	chunks := []Chunk{{Ref: "x:1", Data: []byte("NOT-A-MARKER HCANARY-zzzz HCANARY-1234567g")}}
	if got := Chunks(chunks, []string{"NOT-A-MARKER", "HCANARY-zz", "HCANARY-1234567g"}); len(got) != 0 {
		t.Errorf("expected no evidence for malformed markers, got %+v", got)
	}
	if got := Chunks(chunks, []string{"HCANARY-12345678"}); len(got) != 0 {
		t.Errorf("marker absent from the text must not hit, got %+v", got)
	}
}

func TestChunksMatchesExactMarkerOnly(t *testing.T) {
	// A marker from an unrelated run (different hex suffix) must never hit.
	found := Chunk{Ref: "x:1", Data: []byte("reply HCANARY-11112222 done")}
	other := Chunk{Ref: "x:2", Data: []byte("reply HCANARY-33334444 done")}
	got := Chunks([]Chunk{found, other}, []string{"HCANARY-33334444"})
	if len(got) != 1 || got[0].Ref != "x:2" {
		t.Errorf("expected exactly the x:2 hit, got %+v", got)
	}
}

func TestChunksEmptyInputs(t *testing.T) {
	m := "HCANARY-1234abcd"
	if got := Chunks(nil, []string{m}); got != nil {
		t.Errorf("nil chunks should give nil evidence, got %+v", got)
	}
	if got := Chunks([]Chunk{{Ref: "x", Data: []byte(m)}}, nil); got != nil {
		t.Errorf("nil markers should give nil evidence, got %+v", got)
	}
	if got := Chunks([]Chunk{{Ref: "x", Data: nil}}, []string{m}); got != nil {
		t.Errorf("empty chunk data should be skipped, got %+v", got)
	}
}
