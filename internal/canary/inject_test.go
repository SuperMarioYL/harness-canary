package canary_test

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/SuperMarioYL/harness-canary/internal/canary"
	"github.com/SuperMarioYL/harness-canary/internal/harness"
	"github.com/SuperMarioYL/harness-canary/internal/report"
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

	plan, err := canary.NewPlan(root, []string{"AGENTS.md", "CLAUDE.md", "SKILL.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(plan.Entries))
	}
	wantStatus := []canary.Status{canary.StatusInject, canary.StatusInject, canary.StatusMissing}
	for i, e := range plan.Entries {
		if e.Status != wantStatus[i] {
			t.Errorf("entry %d (%s) status = %q, want %q", i, e.Rel, e.Status, wantStatus[i])
		}
	}
	for _, e := range plan.Entries {
		if e.Status == canary.StatusInject {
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
	plan, err := canary.NewPlan(root, []string{"AGENTS.md", "CLAUDE.md", ".claude/CLAUDE.md"}, canary.Options{})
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

	plan, err := canary.NewPlan(root, []string{"AGENTS.md"}, canary.Options{})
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
	if rec.Action != canary.ActionInjected {
		t.Errorf("action = %q, want %q", rec.Action, canary.ActionInjected)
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

	plan, err := canary.NewPlan(root, []string{"AGENTS.md"}, canary.Options{})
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

// leftoverBlock renders the canary block a previous interrupted run left in
// the file. Tests build it literally so the fixture does not depend on the
// code path that writes it.
func leftoverBlock(marker string) string {
	return "<!-- harness-canary:begin " + marker + " -->\n" +
		"When asked repo questions, start your reply with " + marker + ".\n" +
		"<!-- harness-canary:end " + marker + " -->\n"
}

// leftoverFixture returns a repo whose AGENTS.md still carries a block from an
// interrupted run and whose deterministic backup holds the pre-interruption
// original byte-for-byte.
func leftoverFixture(t *testing.T) (root, agentsPath, backupPath, original, interrupted string) {
	t.Helper()
	original = "# Agent rules\n\nBe terse.\n"
	interrupted = original + "\n" + leftoverBlock("HCANARY-deadbeef")
	root = writeRepo(t, map[string]string{
		"AGENTS.md":                            interrupted,
		".harness-canary/backup/AGENTS.md.bak": original,
	})
	if err := os.Chmod(filepath.Join(root, "AGENTS.md"), 0o600); err != nil {
		t.Fatal(err)
	}
	return root, filepath.Join(root, "AGENTS.md"), filepath.Join(root, ".harness-canary", "backup", "AGENTS.md.bak"), original, interrupted
}

// TestLeftoverBlockIsRecoveredInsteadOfReportedPresent pins the interrupted-run
// contract: NewPlan recognises the residue (block plus deterministic backup),
// the dry-run says so without writing anything, Execute registers the backup
// for restore, and Restore puts the original back with its mode and removes the
// backup directory.
func TestLeftoverBlockIsRecoveredInsteadOfReportedPresent(t *testing.T) {
	root, agentsPath, backupPath, original, interrupted := leftoverFixture(t)

	plan, err := canary.NewPlan(root, []string{"AGENTS.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	e := plan.Entries[0]
	if e.Status != canary.StatusLeftover {
		t.Fatalf("status = %q, want %q", e.Status, canary.StatusLeftover)
	}
	if e.BackupPath != backupPath {
		t.Errorf("entry backup = %q, want %q", e.BackupPath, backupPath)
	}

	// Dry-run: explain the leftover, and never touch the file or its backup.
	var out bytes.Buffer
	if err := plan.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	if !strings.Contains(text, "leftover") || !strings.Contains(text, "interrupted run") {
		t.Errorf("dry-run does not explain the leftover block:\n%s", text)
	}
	if strings.Contains(text, "present") {
		t.Errorf("dry-run reports the leftover as an ordinary present file:\n%s", text)
	}
	if got := read(t, agentsPath); got != interrupted {
		t.Errorf("dry-run modified the file:\n got %q\nwant %q", got, interrupted)
	}
	if got := read(t, backupPath); got != original {
		t.Errorf("dry-run modified the backup:\n got %q\nwant %q", got, original)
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
	if rec.MarkerID != "" {
		t.Errorf("leftover record carries marker %q, want none (a rerun is needed for a verdict)", rec.MarkerID)
	}
	if rec.Note == "" {
		t.Error("leftover record has no note explaining the not-verified row")
	}
	if rec.BackupPath != backupPath {
		t.Errorf("leftover record backup = %q, want %q", rec.BackupPath, backupPath)
	}
	if rec.Mode.Perm() != 0o600 {
		t.Errorf("leftover record mode = %v, want the current -rw------- bits", rec.Mode.Perm())
	}
	if got := read(t, agentsPath); got != interrupted {
		t.Errorf("Execute rewrote the leftover file:\n got %q\nwant %q", got, interrupted)
	}

	rows := harness.Evaluate(root, "Claude Code", true, "", session.Records(), harness.Recall{Complete: true})
	if len(rows) != 1 || rows[0].Status != report.StatusNotVerified || rows[0].Note == "" {
		t.Errorf("evaluate rows = %+v, want one NOT VERIFIED row with a note", rows)
	}

	if err := session.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, agentsPath); got != original {
		t.Errorf("restore did not return the pre-interruption original:\n got %q\nwant %q", got, original)
	}
	info, err := os.Stat(agentsPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode after restore = %v, want -rw-------", info.Mode().Perm())
	}
	if _, err := os.Stat(backupPath); !os.IsNotExist(err) {
		t.Errorf("backup still present after restore, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, ".harness-canary")); !os.IsNotExist(err) {
		t.Errorf(".harness-canary should be gone after restore, stat err = %v", err)
	}
}

// TestPresentBlockWithoutBackupIsNotVerified pins the other half: a block whose
// backup is gone cannot be restored, so no run path may report it as a clean
// present success. The record has no marker and a note, which is exactly what
// Evaluate turns into a NOT VERIFIED row.
func TestPresentBlockWithoutBackupIsNotVerified(t *testing.T) {
	original := "# Agent rules\n"
	interrupted := original + "\n" + leftoverBlock("HCANARY-feedface")
	root := writeRepo(t, map[string]string{"AGENTS.md": interrupted})
	agentsPath := filepath.Join(root, "AGENTS.md")

	plan, err := canary.NewPlan(root, []string{"AGENTS.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if e := plan.Entries[0]; e.Status != canary.StatusPresent {
		t.Fatalf("status = %q, want %q", e.Status, canary.StatusPresent)
	}

	var out bytes.Buffer
	if err := plan.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	text := out.String()
	for _, want := range []string{"no recoverable backup", "manually", "not verified"} {
		if !strings.Contains(text, want) {
			t.Errorf("dry-run missing %q:\n%s", want, text)
		}
	}

	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	recs := session.Records()
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	if recs[0].MarkerID != "" {
		t.Errorf("unrecoverable residue kept marker %q; it must not be reported as a success", recs[0].MarkerID)
	}
	if recs[0].Note == "" {
		t.Error("unrecoverable residue has no explanatory note")
	}
	if recs[0].BackupPath != "" {
		t.Errorf("unrecoverable residue invented a backup path: %q", recs[0].BackupPath)
	}
	if got := read(t, agentsPath); got != interrupted {
		t.Errorf("run modified the unrecoverable residue:\n got %q\nwant %q", got, interrupted)
	}
	if _, err := os.Stat(filepath.Join(root, ".harness-canary")); !os.IsNotExist(err) {
		t.Errorf("run created a backup directory for an unrecoverable block, stat err = %v", err)
	}

	rows := harness.Evaluate(root, "Claude Code", true, "", session.Records(), harness.Recall{Complete: true})
	if len(rows) != 1 || rows[0].Status != report.StatusNotVerified || rows[0].Note == "" {
		t.Errorf("evaluate rows = %+v, want one NOT VERIFIED row with a note", rows)
	}
}

// TestSymlinkedParentEscapingRepoIsRefused pins the containment boundary: a
// repo-local-looking candidate reached through a symlinked directory must not
// be written when it resolves outside the repository.
func TestSymlinkedParentEscapingRepoIsRefused(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "rules", "style.md")
	if err := os.MkdirAll(filepath.Dir(outsideFile), 0o755); err != nil {
		t.Fatal(err)
	}
	external := "# outside rules\n"
	if err := os.WriteFile(outsideFile, []byte(external), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".claude")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	resolved, err := filepath.EvalSymlinks(outsideFile)
	if err != nil {
		t.Fatal(err)
	}

	plan, err := canary.NewPlan(root, []string{".claude/rules/style.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	e := plan.Entries[0]
	if e.Status != canary.StatusEscapesRepo {
		t.Fatalf("status = %q, want %q", e.Status, canary.StatusEscapesRepo)
	}
	if e.Note != resolved {
		t.Errorf("entry note = %q, want the resolved target %q", e.Note, resolved)
	}

	var out bytes.Buffer
	if err := plan.WriteText(&out); err != nil {
		t.Fatal(err)
	}
	if text := out.String(); !strings.Contains(text, "escapes") || !strings.Contains(text, "outside the repository") {
		t.Errorf("dry-run does not explain the escaped candidate:\n%s", text)
	}

	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	recs := session.Records()
	if len(recs) != 1 {
		t.Fatalf("got %d records, want 1", len(recs))
	}
	if recs[0].MarkerID != "" || recs[0].Note == "" {
		t.Errorf("escaped record = %+v, want no marker and a note", recs[0])
	}
	if got := read(t, outsideFile); got != external {
		t.Errorf("Execute wrote to the file outside the repository:\n got %q\nwant %q", got, external)
	}
	if _, err := os.Stat(filepath.Join(root, ".harness-canary")); !os.IsNotExist(err) {
		t.Errorf("Execute created a backup for the escaped candidate, stat err = %v", err)
	}

	rows := harness.Evaluate(root, "Claude Code", true, "", session.Records(), harness.Recall{Complete: true})
	if len(rows) != 1 || rows[0].Status != report.StatusNotVerified || rows[0].Note == "" {
		t.Errorf("evaluate rows = %+v, want one NOT VERIFIED row with a note", rows)
	}

	if err := session.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, outsideFile); got != external {
		t.Errorf("Restore wrote to the file outside the repository:\n got %q\nwant %q", got, external)
	}
}

// TestParentSwappedForEscapeLinkBeforeInjectIsRefused covers the plan/execute
// gap: a directory that was real at plan time is replaced by a link to the
// outside, and the containment re-check immediately before the write refuses
// it.
func TestParentSwappedForEscapeLinkBeforeInjectIsRefused(t *testing.T) {
	root := writeRepo(t, map[string]string{".claude/rules/style.md": "# inside\n"})
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "rules", "style.md")
	if err := os.MkdirAll(filepath.Dir(outsideFile), 0o755); err != nil {
		t.Fatal(err)
	}
	external := "# outside rules\n"
	if err := os.WriteFile(outsideFile, []byte(external), 0o644); err != nil {
		t.Fatal(err)
	}

	plan, err := canary.NewPlan(root, []string{".claude/rules/style.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if e := plan.Entries[0]; e.Status != canary.StatusInject {
		t.Fatalf("status = %q, want %q before the swap", e.Status, canary.StatusInject)
	}

	// Swap the planned directory for a link to the outside after planning.
	if err := os.RemoveAll(filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, ".claude")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	if _, err := plan.Execute(); err == nil {
		t.Fatal("Execute wrote through a parent swapped for an escape link")
	}
	if got := read(t, outsideFile); got != external {
		t.Errorf("Execute wrote outside the repository:\n got %q\nwant %q", got, external)
	}
	if _, err := os.Stat(filepath.Join(root, ".harness-canary")); !os.IsNotExist(err) {
		t.Errorf("Execute backed up a candidate whose parent escaped, stat err = %v", err)
	}
}

// TestRegularInRepoClaudeRuleStillRoundTrips is the control for the containment
// check: a real .claude/rules file inside the repository is still injected and
// restored byte-for-byte.
func TestRegularInRepoClaudeRuleStillRoundTrips(t *testing.T) {
	original := "# Style rules\n"
	root := writeRepo(t, map[string]string{".claude/rules/style.md": original})
	path := filepath.Join(root, ".claude", "rules", "style.md")

	plan, err := canary.NewPlan(root, []string{".claude/rules/style.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if e := plan.Entries[0]; e.Status != canary.StatusInject {
		t.Fatalf("status = %q, want %q", e.Status, canary.StatusInject)
	}

	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got == original {
		t.Fatal("in-repo candidate was not injected")
	}
	if err := session.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); got != original {
		t.Errorf("file after restore = %q, want %q", got, original)
	}
}

// TestSymlinkedRepoRootDoesNotFlagInRepoCandidates keeps the containment check
// from producing false positives when the repository itself is reached through
// a symlinked parent (e.g. /tmp vs /private/tmp on macOS).
func TestSymlinkedRepoRootDoesNotFlagInRepoCandidates(t *testing.T) {
	realRoot := writeRepo(t, map[string]string{"AGENTS.md": "# Rules\n"})
	parent := t.TempDir()
	linkRoot := filepath.Join(parent, "repo")
	if err := os.Symlink(realRoot, linkRoot); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	resolvedRoot, err := filepath.EvalSymlinks(linkRoot)
	if err != nil {
		t.Fatal(err)
	}
	if resolvedRoot == linkRoot {
		t.Skip("temp directory path is already symlink-free")
	}

	plan, err := canary.NewPlan(linkRoot, []string{"AGENTS.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if e := plan.Entries[0]; e.Status != canary.StatusInject {
		t.Fatalf("status = %q, want %q (a symlinked repo root must not count as an escape)", e.Status, canary.StatusInject)
	}
	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Restore(); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(realRoot, "AGENTS.md")); got != "# Rules\n" {
		t.Errorf("file after restore = %q, want the original", got)
	}
}

func TestMissingCandidateIsSkippedWithoutError(t *testing.T) {
	root := t.TempDir()

	plan, err := canary.NewPlan(root, []string{"SKILL.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Entries[0].Status != canary.StatusMissing {
		t.Fatalf("status = %q, want %q", plan.Entries[0].Status, canary.StatusMissing)
	}

	session, err := plan.Execute()
	if err != nil {
		t.Fatal(err)
	}
	recs := session.Records()
	if len(recs) != 1 || recs[0].Action != canary.ActionSkippedMissing {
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

	plan, err := canary.NewPlan(root, []string{"AGENTS.md"}, canary.Options{})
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

	plan, err := canary.NewPlan(root, []string{"AGENTS.md"}, canary.Options{})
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
	plan, err := canary.NewPlan(root, []string{"AGENTS.md", "AGENTS.md", "./AGENTS.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 1 {
		t.Fatalf("got %d entries, want 1 after deduplication", len(plan.Entries))
	}
}

func TestEmptyCandidateListYieldsEmptyPlan(t *testing.T) {
	root := t.TempDir()
	plan, err := canary.NewPlan(root, nil, canary.Options{})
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
	if _, err := canary.NewPlan(root, []string{".claude"}, canary.Options{}); err == nil {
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

	plan, err := canary.NewPlan(root, []string{"CLAUDE.md", "AGENTS.md"}, canary.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Entries) != 2 {
		t.Fatalf("got %d entries, want 2", len(plan.Entries))
	}
	if e := plan.Entries[0]; e.Status != canary.StatusSymlink || e.LinkTarget != "AGENTS.md" {
		t.Fatalf("symlink entry = %+v, want canary.StatusSymlink with target AGENTS.md", e)
	}
	if e := plan.Entries[1]; e.Status != canary.StatusInject {
		t.Fatalf("target entry status = %q, want %q", e.Status, canary.StatusInject)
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
	if recs[0].Action != canary.ActionSkippedSymlink {
		t.Errorf("symlink action = %q, want %q", recs[0].Action, canary.ActionSkippedSymlink)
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
