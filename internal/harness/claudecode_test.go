package harness

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestEncodeClaudeProjectPath(t *testing.T) {
	cases := []struct{ root, want string }{
		{"/Users/me/repo", "-Users-me-repo"},
		{"/Users/me/my.repo", "-Users-me-my-repo"},
		{"/Users/me/a-b.c/e", "-Users-me-a-b-c-e"},
	}
	for _, tc := range cases {
		if got := encodeClaudeProjectPath(tc.root); got != tc.want {
			t.Errorf("encodeClaudeProjectPath(%q) = %q, want %q", tc.root, got, tc.want)
		}
	}
}

func TestClaudeCodeParseTranscriptUsesProjectDir(t *testing.T) {
	home := withFakeHome(t)
	root := filepath.Join(home, "work", "demo")
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	marker := "HCANARY-0a1b2c3d"
	projectDir := filepath.Join(home, ".claude", "projects", encodeClaudeProjectPath(root))
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// The transcript line shape mirrors real assistant records loosely —
	// recall is a raw substring scan, so a plain JSONL line suffices.
	session := filepath.Join(projectDir, "0f0e0d0c-0000-0000-0000-000000000000.jsonl")
	line := `{"type":"user","message":{"content":"reply cites ` + marker + ` here"}}` + "\n"
	if err := os.WriteFile(session, []byte(line), 0o644); err != nil {
		t.Fatal(err)
	}

	c := NewClaudeCode(root)
	rec, err := c.ParseTranscript([]string{marker}, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !rec.Complete || len(rec.Evidence) != 1 || rec.Evidence[0].Marker != marker {
		t.Fatalf("recall = %+v, want one complete hit", rec)
	}
}

func TestClaudeCodeParseTranscriptMissingStore(t *testing.T) {
	withFakeHome(t)
	root := "/does/not/matter"
	c := NewClaudeCode(root)
	rec, err := c.ParseTranscript([]string{"HCANARY-0a1b2c3d"}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Complete || len(rec.Evidence) != 0 {
		t.Fatalf("recall = %+v, want incomplete with no evidence", rec)
	}
	if len(rec.Notes) == 0 {
		t.Fatal("missing transcript store should be recorded as a note")
	}
}
