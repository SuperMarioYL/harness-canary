package harness

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/SuperMarioYL/harness-canary/internal/canary"
	"github.com/SuperMarioYL/harness-canary/internal/report"
	"github.com/SuperMarioYL/harness-canary/internal/scan"
)

// fakeAdapter implements Adapter for interface tests.
type fakeAdapter struct {
	name  string
	paths []string
}

func (f *fakeAdapter) Name() string  { return f.name }
func (f *fakeAdapter) Title() string { return strings.ToUpper(f.name) }
func (f *fakeAdapter) Detect() Install {
	return Install{State: NotInstalled, Detail: "fake"}
}
func (f *fakeAdapter) ConfigPaths() []string { return f.paths }
func (f *fakeAdapter) RunProbe(ProbeTask) (ProbeResult, error) {
	return ProbeResult{}, nil
}
func (f *fakeAdapter) ParseTranscript([]string, time.Time) (Recall, error) {
	return Recall{Complete: true}, nil
}

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

// withFakeHome points userHomeDir at a temp dir for the test's lifetime.
func withFakeHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	orig := userHomeDir
	userHomeDir = func() (string, error) { return home, nil }
	t.Cleanup(func() { userHomeDir = orig })
	return home
}

func TestCandidatesExpandsGlobsAndDedups(t *testing.T) {
	root := t.TempDir()
	write := func(rel string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("rules\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("AGENTS.md")
	write(".zcode/AGENTS.md")
	write(".zcode/skills/alpha/SKILL.md")
	write(".zcode/skills/beta/SKILL.md")

	got := Candidates(root, []Adapter{
		&fakeAdapter{name: "a", paths: []string{"AGENTS.md"}},
		&fakeAdapter{name: "b", paths: []string{
			"AGENTS.md",
			".zcode/AGENTS.md",
			".zcode/skills/*/SKILL.md",
			"CLAUDE.md",          // literal missing file is kept for the dry-run plan
			"missing/*/SKILL.md", // glob with no match is dropped
		}},
	})
	want := []string{
		"AGENTS.md",
		".zcode/AGENTS.md",
		".zcode/skills/alpha/SKILL.md",
		".zcode/skills/beta/SKILL.md",
		"CLAUDE.md",
	}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("candidates[%d] = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestEvaluateVerdicts(t *testing.T) {
	root := t.TempDir()
	a := filepath.Join(root, "AGENTS.md")
	b := filepath.Join(root, "CLAUDE.md")
	m1, m2 := "HCANARY-11112222", "HCANARY-33334444"
	records := []canary.Record{
		{Path: a, MarkerID: m1},
		{Path: b, MarkerID: m2},
		{Path: filepath.Join(root, "missing.md"), MarkerID: ""}, // skipped
	}
	recall := Recall{
		Complete: true,
		Evidence: []scan.Evidence{{Marker: m1, Ref: "/t/rollout.jsonl:9"}},
	}

	rows := Evaluate(root, "Codex", true, "", records, recall)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2 (missing record skipped): %+v", len(rows), rows)
	}
	if rows[0].Status != report.StatusLoaded || rows[0].Evidence != "/t/rollout.jsonl:9" {
		t.Errorf("row 0 = %+v, want loaded with evidence", rows[0])
	}
	if rows[0].File != "AGENTS.md" || rows[0].Harness != "Codex" {
		t.Errorf("row 0 identity wrong: %+v", rows[0])
	}
	if rows[1].Status != report.StatusNotLoaded || rows[1].Evidence != "" {
		t.Errorf("row 1 = %+v, want not loaded", rows[1])
	}

	unverified := Evaluate(root, "Codex", false, "codex CLI not on PATH", records, recall)
	for _, row := range unverified {
		if row.Status != report.StatusNotVerified || row.Note != "codex CLI not on PATH" {
			t.Errorf("unverified row = %+v, want not-verified with note", row)
		}
	}
}

// TestEvaluateSymlinkRecordIsExplicitlyNotVerified keeps a skipped symlink
// visible in the report: it has no marker, but a record note must still turn
// into a not-verified row instead of silently disappearing.
func TestEvaluateSymlinkRecordIsExplicitlyNotVerified(t *testing.T) {
	root := t.TempDir()
	note := "symlinked instruction file left untouched (-> AGENTS.md); not verified"
	records := []canary.Record{
		{Path: filepath.Join(root, "CLAUDE.md"), Action: canary.ActionSkippedSymlink, Note: note},
	}

	rows := Evaluate(root, "Codex", true, "", records, Recall{Complete: true})
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1: %+v", len(rows), rows)
	}
	if rows[0].Status != report.StatusNotVerified || rows[0].Note != note {
		t.Errorf("row = %+v, want not-verified with the symlink note", rows[0])
	}
	if rows[0].File != "CLAUDE.md" {
		t.Errorf("row file = %q, want CLAUDE.md", rows[0].File)
	}
}

func TestDetectInstallStates(t *testing.T) {
	home := withFakeHome(t)
	emptyBin := t.TempDir() // nothing on PATH
	t.Setenv("PATH", emptyBin)

	// Not installed: no CLI, no home marker.
	if got := detectInstall("codex", ".codex"); got.State != NotInstalled {
		t.Errorf("empty machine: got %+v, want NotInstalled", got)
	}

	// Desktop install: home marker exists, CLI absent.
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	got := detectInstall("codex", ".codex")
	if got.State != CLIMissing || got.Probeable() {
		t.Errorf("desktop install: got %+v, want CLIMissing", got)
	}
	if !strings.Contains(got.Detail, "desktop install") {
		t.Errorf("desktop install detail should explain itself: %q", got.Detail)
	}

	// CLI on PATH wins.
	binDir := t.TempDir()
	writeExecutable(t, filepath.Join(binDir, "codex"), "#!/bin/sh\ntrue\n")
	t.Setenv("PATH", binDir)
	got = detectInstall("codex", ".codex")
	if got.State != CLIReady || got.CLIBin == "" || !got.Probeable() {
		t.Errorf("cli install: got %+v, want CLIReady", got)
	}
}

func TestAllAdaptersSortedByName(t *testing.T) {
	n := len(adapterCtors)
	t.Cleanup(func() { adapterCtors = adapterCtors[:n] })
	Register(func(string) Adapter { return &fakeAdapter{name: "aaa"} })

	var names []string
	for _, a := range All(t.TempDir()) {
		names = append(names, a.Name())
	}
	want := []string{"aaa", "claudecode", "codex", "zcode"}
	if len(names) != len(want) {
		t.Fatalf("All() = %v, want %v", names, want)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("All()[%d] = %q, want %q", i, names[i], want[i])
		}
	}
}

func TestRecentJSONLFiles(t *testing.T) {
	root := t.TempDir()
	newer := filepath.Join(root, "rollout-new.jsonl")
	older := filepath.Join(root, "rollout-old.jsonl")
	os.WriteFile(newer, []byte("x\n"), 0o644)
	os.WriteFile(older, []byte("y\n"), 0o644)
	old := time.Now().Add(-2 * time.Hour)
	if err := os.Chtimes(older, old, old); err != nil {
		t.Fatal(err)
	}
	jsonl := func(d fs.DirEntry) bool { return strings.HasSuffix(d.Name(), ".jsonl") }

	// since filters old files.
	files, notes, ok := recentJSONLFiles(root, time.Now().Add(-time.Hour), jsonl)
	if !ok || len(files) != 1 || filepath.Base(files[0]) != "rollout-new.jsonl" || len(notes) != 0 {
		t.Errorf("since filter: files=%v notes=%v ok=%v", files, notes, ok)
	}

	// zero since keeps both, newest first.
	files, _, ok = recentJSONLFiles(root, time.Time{}, jsonl)
	if !ok || len(files) != 2 || filepath.Base(files[0]) != "rollout-new.jsonl" {
		t.Errorf("zero since: files=%v ok=%v, want newest first", files, ok)
	}

	// missing store is a note, not an error.
	files, notes, ok = recentJSONLFiles(filepath.Join(root, "nope"), time.Time{}, jsonl)
	if ok || files != nil || len(notes) != 1 {
		t.Errorf("missing store: files=%v notes=%v ok=%v", files, notes, ok)
	}
}

func TestScanJSONLFileLongLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	m := "HCANARY-abcdef12"
	content := "{\"small\":1}\n" + strings.Repeat("x", 300_000) + m + "\n"
	os.WriteFile(path, []byte(content), 0o644)

	evs, err := scanJSONLFile(path, []string{m})
	if err != nil {
		t.Fatal(err)
	}
	if len(evs) != 1 || evs[0].Marker != m || !strings.HasSuffix(evs[0].Ref, ":2") {
		t.Errorf("evidence = %+v, want one hit on line 2", evs)
	}
}

func TestScanJSONLFilesStopsWhenAllFound(t *testing.T) {
	dir := t.TempDir()
	m1, m2 := "HCANARY-11111111", "HCANARY-22222222"
	p1 := filepath.Join(dir, "a.jsonl")
	p2 := filepath.Join(dir, "b.jsonl")
	os.WriteFile(p1, []byte("has "+m1+"\n"), 0o644)
	os.WriteFile(p2, []byte("has "+m2+"\n"), 0o644)

	rec := Recall{}
	scanJSONLFiles(&rec, []string{p1, p2}, []string{m1, m2})
	if len(rec.Evidence) != 2 {
		t.Fatalf("evidence = %+v, want both markers", rec.Evidence)
	}
	if len(rec.Sources) != 2 {
		t.Errorf("sources = %v, want both files scanned", rec.Sources)
	}

	// When the first file proves everything, the second is never read.
	rec = Recall{}
	scanJSONLFiles(&rec, []string{p1, p1}, []string{m1})
	if len(rec.Evidence) != 1 || len(rec.Sources) != 1 {
		t.Errorf("early stop: evidence=%+v sources=%v", rec.Evidence, rec.Sources)
	}
}

func TestAbbreviateHome(t *testing.T) {
	home := withFakeHome(t)
	sep := string(filepath.Separator)
	cases := map[string]string{
		home:                              "~",
		home + sep + ".codex" + sep + "x": "~" + sep + ".codex" + sep + "x",
		"/elsewhere/path":                 "/elsewhere/path",
	}
	for in, want := range cases {
		if got := abbreviateHome(in); got != want {
			t.Errorf("abbreviateHome(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestUserHomeDirErrorDegrades(t *testing.T) {
	orig := userHomeDir
	userHomeDir = func() (string, error) { return "", errors.New("no home") }
	t.Cleanup(func() { userHomeDir = orig })
	t.Setenv("PATH", t.TempDir()) // no CLI either

	if got := detectInstall("codex", ".codex"); got.State != NotInstalled {
		t.Errorf("home error should degrade to NotInstalled, got %+v", got)
	}
	if got := abbreviateHome("/tmp/x"); got != "/tmp/x" {
		t.Errorf("home error should leave paths alone, got %q", got)
	}
}

// hasNote reports whether any note contains substr.
func hasNote(notes []string, substr string) bool {
	for _, note := range notes {
		if strings.Contains(note, substr) {
			return true
		}
	}
	return false
}

// hasEvidence reports whether marker was recalled.
func hasEvidence(evs []scan.Evidence, marker string) bool {
	for _, ev := range evs {
		if ev.Marker == marker {
			return true
		}
	}
	return false
}

// TestClaudeTranscriptReadErrorIsIncomplete pins the never-a-false-red rule:
// a session that lists but cannot be read end to end leaves the store
// incomplete, so an absent marker becomes NOT VERIFIED (with the read-error
// note kept), not a trusted NOT LOADED. The control changes only the second
// session's read permission.
func TestClaudeTranscriptReadErrorIsIncomplete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: mode 000 does not deny reads")
	}
	root := t.TempDir()
	home := withFakeHome(t)
	projectDir := filepath.Join(home, ".claude", "projects", encodeClaudeProjectPath(root))
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	const hit, miss = "HCANARY-feed0001", "HCANARY-feed0002"
	if err := os.WriteFile(filepath.Join(projectDir, "session-1.jsonl"),
		[]byte("assistant: "+hit+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	unreadable := filepath.Join(projectDir, "session-2.jsonl")
	if err := os.WriteFile(unreadable, []byte("assistant: unrelated reply\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(unreadable, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(unreadable, 0o644) })

	adapter := NewClaudeCode(root)
	recall, err := adapter.ParseTranscript([]string{hit, miss}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if recall.Complete {
		t.Fatalf("unreadable session must leave the store incomplete: %+v", recall)
	}
	if !hasNote(recall.Notes, "cannot scan") {
		t.Errorf("notes = %v, want a cannot-scan diagnostic", recall.Notes)
	}
	if !hasEvidence(recall.Evidence, hit) {
		t.Errorf("readable session evidence lost: %+v", recall.Evidence)
	}
	records := []canary.Record{{Path: filepath.Join(root, "AGENTS.md"), MarkerID: miss}}
	note := "transcript store incomplete: " + strings.Join(recall.Notes, "; ")
	rows := Evaluate(root, "Claude Code", recall.Complete, note, records, recall)
	if len(rows) != 1 || rows[0].Status != report.StatusNotVerified {
		t.Fatalf("rows = %+v, want one NOT VERIFIED row (never a trusted red)", rows)
	}

	// Control: the same fixture with the second session readable and
	// marker-free is a fully read store, so the absent marker is a red.
	if err := os.Chmod(unreadable, 0o644); err != nil {
		t.Fatal(err)
	}
	recall, err = adapter.ParseTranscript([]string{hit, miss}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if !recall.Complete {
		t.Fatalf("fully readable store must be complete: %+v", recall)
	}
	rows = Evaluate(root, "Claude Code", recall.Complete, "", records, recall)
	if len(rows) != 1 || rows[0].Status != report.StatusNotLoaded {
		t.Fatalf("control rows = %+v, want one NOT LOADED red", rows)
	}
}

// TestCodexTranscriptReadErrorIsNotVerified is the Codex equivalent: an
// unreadable rollout file leaves the store incomplete and the row NOT
// VERIFIED instead of a false red.
func TestCodexTranscriptReadErrorIsNotVerified(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: mode 000 does not deny reads")
	}
	root := t.TempDir()
	home := withFakeHome(t)
	sessions := filepath.Join(home, ".codex", "sessions", "2026", "12", "13")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	rollout := filepath.Join(sessions, "rollout-unreadable.jsonl")
	if err := os.WriteFile(rollout, []byte("assistant: unrelated reply\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(rollout, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(rollout, 0o644) })

	const miss = "HCANARY-feed0003"
	recall, err := NewCodex(root).ParseTranscript([]string{miss}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if recall.Complete || !hasNote(recall.Notes, "cannot scan") {
		t.Fatalf("unreadable rollout should be incomplete with a note: %+v", recall)
	}
	records := []canary.Record{{Path: filepath.Join(root, "AGENTS.md"), MarkerID: miss}}
	note := "transcript store incomplete: " + strings.Join(recall.Notes, "; ")
	rows := Evaluate(root, "Codex", recall.Complete, note, records, recall)
	if len(rows) != 1 || rows[0].Status != report.StatusNotVerified {
		t.Fatalf("rows = %+v, want one NOT VERIFIED row", rows)
	}
}

// TestTranscriptUnreadableStoreDirIsNotVerified pins the existing walk-error
// path: a store directory that cannot be read at all stays incomplete and
// never produces a trusted red.
func TestTranscriptUnreadableStoreDirIsNotVerified(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: mode 000 does not deny reads")
	}
	root := t.TempDir()
	home := withFakeHome(t)
	store := filepath.Join(home, ".codex", "sessions")
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(store, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(store, 0o755) })

	const miss = "HCANARY-feed0004"
	recall, err := NewCodex(root).ParseTranscript([]string{miss}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	if recall.Complete || len(recall.Notes) == 0 {
		t.Fatalf("unreadable store dir should be incomplete with notes: %+v", recall)
	}
	records := []canary.Record{{Path: filepath.Join(root, "AGENTS.md"), MarkerID: miss}}
	note := "transcript store incomplete: " + strings.Join(recall.Notes, "; ")
	rows := Evaluate(root, "Codex", recall.Complete, note, records, recall)
	if len(rows) != 1 || rows[0].Status != report.StatusNotVerified {
		t.Fatalf("rows = %+v, want one NOT VERIFIED row", rows)
	}
}

// TestRunProbeCmdBoundsInheritedPipe covers the descendant that outlives the
// probe while holding stdout/stderr: WaitDelay abandons the pipes and the run
// must report the existing timeout error, never a nil success.
func TestRunProbeCmdBoundsInheritedPipe(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable")
	}
	output, duration, err := runProbeCmd("/bin/sh", []string{"-c", "( sleep 60 ) &"},
		t.TempDir(), 300*time.Millisecond)
	if err == nil {
		t.Fatalf("inherited pipe returned nil error (output %q)", output)
	}
	if !strings.Contains(err.Error(), "probe timed out after 300ms") {
		t.Errorf("error = %v, want the existing timeout text", err)
	}
	if duration > 6*time.Second {
		t.Errorf("probe returned after %s, want at most the deadline plus WaitDelay", duration)
	}
}

// TestRunProbeCmdKillsAtDeadline keeps the direct-child timeout contract.
func TestRunProbeCmdKillsAtDeadline(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable")
	}
	_, duration, err := runProbeCmd("/bin/sh", []string{"-c", "sleep 10"},
		t.TempDir(), 300*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "probe timed out after 300ms") {
		t.Fatalf("err = %v, want the existing timeout text", err)
	}
	if duration > 3*time.Second {
		t.Errorf("probe returned after %s, want roughly the 300ms budget", duration)
	}
}

// TestRunProbeCmdDetachedHelperDoesNotExtendRun is the control: a background
// helper detached from stdout/stderr does not hold the run open.
func TestRunProbeCmdDetachedHelperDoesNotExtendRun(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable")
	}
	output, duration, err := runProbeCmd("/bin/sh",
		[]string{"-c", "echo ok; ( sleep 60 ) >/dev/null 2>&1 &"},
		t.TempDir(), 300*time.Millisecond)
	if err != nil {
		t.Fatalf("detached helper should not fail the probe: %v", err)
	}
	if !strings.Contains(output, "ok") {
		t.Errorf("output = %q, want the captured echo", output)
	}
	if duration > 3*time.Second {
		t.Errorf("probe returned after %s, want promptly", duration)
	}
}

// TestRunProbeCmdSuccessWithinBudget keeps the ordinary success path: a CLI
// that exits before the deadline returns nil with its captured output.
func TestRunProbeCmdSuccessWithinBudget(t *testing.T) {
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable")
	}
	output, _, err := runProbeCmd("/bin/sh", []string{"-c", "echo hello"},
		t.TempDir(), 5*time.Second)
	if err != nil {
		t.Fatalf("probe failed: %v", err)
	}
	if !strings.Contains(output, "hello") {
		t.Errorf("output = %q, want captured stdout", output)
	}
}
