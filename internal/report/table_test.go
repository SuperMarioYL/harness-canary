package report

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestAnyRed(t *testing.T) {
	r := Report{Rows: []Row{
		{Harness: "Codex", File: "AGENTS.md", Status: StatusLoaded},
		{Harness: "Codex", File: ".zcode/AGENTS.md", Status: StatusNotVerified, Note: "no CLI"},
	}}
	if r.AnyRed() {
		t.Error("green/not-verified report must not be red")
	}
	r.Rows = append(r.Rows, Row{Harness: "ZCode", File: "AGENTS.md", Status: StatusNotLoaded})
	if !r.AnyRed() {
		t.Error("report with a not-loaded row must be red")
	}
}

// TestWriteJSONEmptyRowsIsArray pins the documented --json shape: rows is
// always an array, so consumers can iterate it on a run that detected nothing.
func TestWriteJSONEmptyRowsIsArray(t *testing.T) {
	var buf bytes.Buffer
	if err := (Report{Root: "/empty"}).WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), `"rows": []`) {
		t.Errorf("empty report should emit an empty rows array, got:\n%s", buf.String())
	}
	var got struct {
		Rows []Row `json:"rows"`
	}
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, buf.String())
	}
	if got.Rows == nil {
		t.Error("rows decoded to nil, want an empty list")
	}
}

func TestWriteJSON(t *testing.T) {
	r := Report{
		Root: "/repo",
		Rows: []Row{
			{Harness: "Codex", File: "AGENTS.md", Status: StatusLoaded, Evidence: "/tmp/rollout.jsonl:7"},
			{Harness: "ZCode", File: "AGENTS.md", Status: StatusNotVerified, Note: "zcode CLI not on PATH"},
		},
	}
	var buf bytes.Buffer
	if err := r.WriteJSON(&buf); err != nil {
		t.Fatal(err)
	}
	var got Report
	if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, buf.String())
	}
	if got.Root != "/repo" || len(got.Rows) != 2 {
		t.Errorf("round-trip mismatch: %+v", got)
	}
	if got.Rows[0].Status != StatusLoaded || got.Rows[0].Evidence == "" {
		t.Errorf("row 0 mismatch: %+v", got.Rows[0])
	}
	if got.Rows[1].Note != "zcode CLI not on PATH" {
		t.Errorf("row 1 note mismatch: %+v", got.Rows[1])
	}
}

func TestWriteTextLayout(t *testing.T) {
	r := Report{
		Root: "/repo",
		Rows: []Row{
			{Harness: "Codex", File: "AGENTS.md", Status: StatusLoaded, Evidence: "/Users/u/.codex/sessions/2026/09/24/rollout-x.jsonl:3"},
			{Harness: "ZCode", File: "AGENTS.md", Status: StatusNotLoaded},
			{Harness: "ZCode", File: ".zcode/AGENTS.md", Status: StatusNotVerified, Note: "zcode CLI not on PATH (desktop install)"},
		},
	}
	var buf bytes.Buffer
	if err := r.WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	for _, want := range []string{
		"harness-canary report",
		"root: /repo",
		"AGENTS.md",
		"LOADED",
		"NOT LOADED",
		"NOT VERIFIED",
		"zcode CLI not on PATH (desktop install)",
		"1 loaded, 1 not loaded, 1 not verified",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("table output missing %q:\n%s", want, out)
		}
	}
}

func TestWriteTextEmpty(t *testing.T) {
	var buf bytes.Buffer
	if err := (Report{Root: "/repo"}).WriteText(&buf); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(buf.String(), "no instruction files with canary markers") {
		t.Errorf("empty report should explain itself, got:\n%s", buf.String())
	}
}

func TestTruncateMiddle(t *testing.T) {
	cases := []struct {
		in    string
		max   int
		want  string
		same  bool // want == in when short enough
		keepN int  // expected rune count when truncated
	}{
		{"short", 10, "short", true, 0},
		{"/very/long/path/to/rollout.jsonl:123", 10, "", false, 10},
		{"abcde", 5, "abcde", true, 0},
		{"abcdef", 5, "", false, 5},
	}
	for _, c := range cases {
		got := truncateMiddle(c.in, c.max)
		if c.same {
			if got != c.in {
				t.Errorf("truncateMiddle(%q, %d) = %q, want unchanged", c.in, c.max, got)
			}
			continue
		}
		if n := len([]rune(got)); n != c.keepN {
			t.Errorf("truncateMiddle(%q, %d) = %q, want %d runes, got %d", c.in, c.max, got, c.keepN, n)
		}
		if !strings.Contains(got, "…") {
			t.Errorf("truncateMiddle(%q, %d) = %q, want an ellipsis", c.in, c.max, got)
		}
	}
}
