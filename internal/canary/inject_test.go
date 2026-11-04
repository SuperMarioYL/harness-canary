package canary

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var exactMarkerPattern = regexp.MustCompile(`^HCANARY-[0-9a-f]{8}$`)

func writeRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestNewPlanDetectsFilesAndPrintsPlanWithoutTouchingThem(t *testing.T) {
	agents := "# Agent rules\n\nBe terse.\n"
	claude := "# Claude rules\n"
	root := writeRepo(t, map[string]string{
		"AGENTS.md": agents,
		"CLAUDE.md": claude,
	})

	plan, err := NewPlan(root, []string{"AGENTS.md", "CLAUDE.md", "SKILL.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(plan.Entries))
	}
	wantStatus := []Status{StatusInject, StatusInject, StatusMissing}
	for i, e := range plan.Entries {
		if e.Status != wantStatus[i] {
			t.Errorf("entry %d (%s) status = %q, want %q", i, e.Rel, e.Status, wantStatus[i])
		}
	}
	for _, e := range plan.Entries {
		if e.Status == StatusInject {
			if !exactMarkerPattern.MatchString(e.Marker) {
				t.Errorf("%s: marker %q does not match the HCANARY-<8hex> format", e.Rel, e.Marker)
			}
			if !strings.Contains(e.Rule, e.Marker) {
				t.Errorf("%s: rule %q does not carry its marker", e.Rel, e.Rule)
			}
			if e.Block == "" {
				t.Errorf("%s: planned block is empty", e.Rel)
			}
		}
	}

	var out bytes.Buffer
	if err := plan.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"AGENTS.md", "CLAUDE.md", "SKILL.md", "missing", "HCANARY-"} {
		if !strings.Contains(text, want) {
			t.Errorf("plan output missing %q:\n%s", want, text)
		}
	}

	// A dry-run must not touch any file.
	for name, want := range map[string]string{"AGENTS.md": agents, "CLAUDE.md": claude} {
		if got := read(t, filepath.Join(root, name)); got != want {
			t.Errorf("%s changed after dry-run:\n got %q\nwant %q", name, got, want)
		}
	}
}

func TestPlanAssignsUniqueMarkerPerFile(t *testing.T) {
	root := writeRepo(t, map[string]string{
		"AGENTS.md":         "a\n",
		"CLAUDE.md":         "b\n",
		".claude/CLAUDE.md": "c\n",
	})
	plan, err := NewPlan(root, []string{"AGENTS.md", "CLAUDE.md", ".claude/CLAUDE.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range plan.Entries {
		if seen[e.Marker] {
			t.Errorf("marker %q assigned to more than one file", e.Marker)
		}
		seen[e.Marker] = true
	}
}

func TestExecuteInjectsAndRestoreLeavesOriginalBytes(t *testing.T) {
	agents := "# Agent rules\n\nBe terse.\n"
	root := writeRepo(t, map[string]string{"AGENTS.md": agents})
	agentsPath := filepath.Join(root, "AGENTS.md")

	plan, err := NewPlan(root, []string{"AGENTS.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}

	recs := session.Records()
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	rec := recs[0]
	if rec.Action != ActionInjected {
		t.Errorf("action = %q, want %q", rec.Action, ActionInjected)
	}
	if rec.MarkerID != plan.Entries[0].Marker {
		t.Errorf("record marker %q, want planned marker %q", rec.MarkerID, plan.Entries[0].Marker)
	}
	if rec.BackupPath == "" {
		t.Error("injected file has no backup path")
	}

	// The injected file keeps its original content and carries the block:
	// begin tag, rule line, end tag — one marker occurrence each.
	got := read(t, agentsPath)
	wantModified := agents + "\n" + plan.Entries[0].Block
	if got != wantModified {
		t.Errorf("injected content:\n got %q\nwant %q", got, wantModified)
	}
	if n := strings.Count(got, plan.Entries[0].Marker); n != 3 {
		t.Errorf("marker appears %d times, want 3 (begin, rule, end)", n)
	}

	if err := session.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, agentsPath); got != agents {
		t.Errorf("restore did not return original bytes:\n got %q\nwant %q", got, agents)
	}
	if _, err := os.Stat(filepath.Join(root, ".harness-canary")); !os.IsNotExist(err) {
		t.Errorf(".harness-canary should be gone after restore, stat err = %v", err)
	}
}

func TestRestoreIsIdempotent(t *testing.T) {
	agents := "# rules\n"
	root := writeRepo(t, map[string]string{"AGENTS.md": agents})

	plan, err := NewPlan(root, []string{"AGENTS.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Restore(); err != nil {
		t.Fatalf("first restore: %v", err)
	}
	if err := session.Restore(); err != nil {
		t.Fatalf("second restore: %v", err)
	}
	if got := read(t, filepath.Join(root, "AGENTS.md")); got != agents {
		t.Errorf("file after double restore = %q, want %q", got, agents)
	}
}

func TestSecondRunReusesLeftoverBlockWithoutDuplicating(t *testing.T) {
	agents := "# Agent rules\n"
	root := writeRepo(t, map[string]string{"AGENTS.md": agents})
	agentsPath := filepath.Join(root, "AGENTS.md")

	first, err := NewPlan(root, []string{"AGENTS.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	session1, err := first.Execute()
	if err != nil {
		t.Fatal(err)
	}
	// Simulate a crash right after injection: no restore.
	leftover := read(t, agentsPath)

	second, err := NewPlan(root, []string{"AGENTS.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	e := second.Entries[0]
	if e.Status != StatusPresent {
		t.Fatalf("second plan status = %q, want %q", e.Status, StatusPresent)
	}
	if e.Marker != first.Entries[0].Marker {
		t.Errorf("second plan marker %q, want leftover marker %q", e.Marker, first.Entries[0].Marker)
	}

	session2, err := second.Execute()
	if err != nil {
		t.Fatal(err)
	}
	recs := session2.Records()
	if len(recs) != 1 || recs[0].Action != ActionSkippedPresent {
		t.Fatalf("second run records = %+v, want one skipped-present", recs)
	}
	if recs[0].BackupPath != "" {
		t.Errorf("second run created a backup for a file it did not modify: %q", recs[0].BackupPath)
	}
	if got := read(t, agentsPath); got != leftover {
		t.Errorf("second run modified the file:\n got %q\nwant %q", got, leftover)
	}

	// The first session still cleans up the leftover block.
	if err := session1.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, agentsPath); got != agents {
		t.Errorf("file after cleanup = %q, want original %q", got, agents)
	}
}

func TestMissingCandidateIsSkippedWithoutError(t *testing.T) {
	root := t.TempDir()

	plan, err := NewPlan(root, []string{"SKILL.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Entries[0].Status != StatusMissing {
		t.Fatalf("status = %q, want %q", plan.Entries[0].Status, StatusMissing)
	}

	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	recs := session.Records()
	if len(recs) != 1 || recs[0].Action != ActionSkippedMissing {
		t.Fatalf("records = %+v, want one skipped-missing", recs)
	}
	if recs[0].MarkerID != "" || recs[0].BackupPath != "" {
		t.Errorf("missing file got marker or backup: %+v", recs[0])
	}
	if _, err := os.Stat(filepath.Join(root, ".harness-canary")); !os.IsNotExist(err) {
		t.Errorf("no backup dir should exist when nothing was injected, stat err = %v", err)
	}
	if err := session.Restore(); err != nil {
		t.Fatalf("restore: %v", err)
	}
}

func TestInjectHandlesFileWithoutTrailingNewline(t *testing.T) {
	orig := "# no trailing newline"
	root := writeRepo(t, map[string]string{"AGENTS.md": orig})
	p := filepath.Join(root, "AGENTS.md")

	plan, err := NewPlan(root, []string{"AGENTS.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}

	wantModified := orig + "\n\n" + plan.Entries[0].Block
	if got := read(t, p); got != wantModified {
		t.Errorf("injected content:\n got %q\nwant %q", got, wantModified)
	}
	if err := session.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, p); got != orig {
		t.Errorf("file after restore = %q, want %q", got, orig)
	}
}

func TestRestorePreservesFileMode(t *testing.T) {
	root := t.TempDir()
	p := filepath.Join(root, "AGENTS.md")
	if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	plan, err := NewPlan(root, []string{"AGENTS.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	if perm := session.Records()[0].Mode.Perm(); perm != 0o600 {
		t.Errorf("record mode = %v, want -rw-------", perm)
	}
	if err := session.Restore(); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("mode after restore = %v, want -rw-------", perm)
	}
}

func TestPlanDeduplicatesCandidates(t *testing.T) {
	root := writeRepo(t, map[string]string{"AGENTS.md": "x\n"})
	plan, err := NewPlan(root, []string{"AGENTS.md", "AGENTS.md", "./AGENTS.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 1 {
		t.Fatalf("got %d entries, want 1 after deduplication", len(plan.Entries))
	}
}

func TestEmptyCandidateListYieldsEmptyPlan(t *testing.T) {
	root := t.TempDir()
	plan, err := NewPlan(root, nil, Options{})
	if err != nil {
		t.Fatal(err)
	}
	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	if n := len(session.Records()); n != 0 {
		t.Errorf("got %d records, want 0", n)
	}
	if err := session.Restore(); err != nil {
		t.Fatalf("restore: %v", err)
	}

	var out bytes.Buffer
	if err := plan.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no instruction files") {
		t.Errorf("empty plan output should say so, got:\n%s", out.String())
	}
}

func TestPlanRejectsDirectoryCandidate(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewPlan(root, []string{".claude"}, Options{}); err == nil {
		t.Fatal("expected an error for a directory candidate")
	}
}

// TestSymlinkedCandidateIsSkippedAndLinkSurvives pins the symlink contract: a
// symlinked instruction file is never written through or over, so the link
// still exists after Execute and after Restore. Regression for writeFileAtomic
// renaming a temp file over the link, which replaced CLAUDE.md -> AGENTS.md
// with a regular copy and left the repository typechanged.
func TestSymlinkedCandidateIsSkippedAndLinkSurvives(t *testing.T) {
	agents := "# Agent rules\n"
	root := writeRepo(t, map[string]string{"AGENTS.md": agents})
	link := filepath.Join(root, "CLAUDE.md")
	if err := os.Symlink("AGENTS.md", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	plan, err := NewPlan(root, []string{"CLAUDE.md", "AGENTS.md"}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(plan.Entries))
	}
	if e := plan.Entries[0]; e.Status != StatusSymlink || e.LinkTarget != "AGENTS.md" {
		t.Fatalf("symlink entry = %+v, want StatusSymlink with target AGENTS.md", e)
	}
	if e := plan.Entries[1]; e.Status != StatusInject {
		t.Fatalf("target entry status = %q, want %q", e.Status, StatusInject)
	}

	var out bytes.Buffer
	if err := plan.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "symlink") || !strings.Contains(out.String(), "AGENTS.md") {
		t.Errorf("dry-run plan does not explain the skipped symlink:\n%s", out.String())
	}

	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	recs := session.Records()
	if recs[0].Action != ActionSkippedSymlink {
		t.Errorf("symlink action = %q, want %q", recs[0].Action, ActionSkippedSymlink)
	}
	if recs[0].MarkerID != "" || recs[0].BackupPath != "" {
		t.Errorf("symlinked file got a marker or backup: %+v", recs[0])
	}
	if recs[0].Note == "" {
		t.Error("skipped symlink has no note explaining the not-verified row")
	}

	info, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("Execute replaced the symlink with a regular file")
	}

	if err := session.Restore(); err != nil {
		t.Fatal(err)
	}
	info, err = os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatal("Restore replaced the symlink with a regular file")
	}
	if target, err := os.Readlink(link); err != nil || target != "AGENTS.md" {
		t.Errorf("link target = %q (err %v), want AGENTS.md", target, err)
	}
	if got := read(t, filepath.Join(root, "AGENTS.md")); got != agents {
		t.Errorf("target after restore = %q, want %q", got, agents)
	}
}
