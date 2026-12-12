package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/SuperMarioYL/harness-canary/internal/canary"
	"github.com/SuperMarioYL/harness-canary/internal/harness"
	"github.com/SuperMarioYL/harness-canary/internal/report"
	"github.com/SuperMarioYL/harness-canary/internal/scan"
)

// fakeHarness is a scripted harness.Adapter for verifyAll tests.
type fakeHarness struct {
	probeErr  error
	recall    harness.Recall
	recallErr error
}

func (f *fakeHarness) Name() string  { return "fake" }
func (f *fakeHarness) Title() string { return "Fake" }
func (f *fakeHarness) Detect() harness.Install {
	return harness.Install{State: harness.CLIReady, Detail: "fake CLI"}
}
func (f *fakeHarness) ConfigPaths() []string { return []string{"AGENTS.md"} }
func (f *fakeHarness) RunProbe(harness.ProbeTask) (harness.ProbeResult, error) {
	return harness.ProbeResult{}, f.probeErr
}
func (f *fakeHarness) ParseTranscript([]string, time.Time) (harness.Recall, error) {
	return f.recall, f.recallErr
}

// TestRunRestoresWhenSignalledDuringInject pins the arming order end to end:
// the child runs the real CLI path over a large candidate set and the parent
// sends a signal as soon as the first file carries a canary block, while later
// files are still pending. Restore is armed before the inject loop, so every
// modified file comes back byte-for-byte. The old Execute-then-arm order let
// the default disposition kill the process with blocks and backups on disk,
// which this test would report as unrestored files.
func TestRunRestoresWhenSignalledDuringInject(t *testing.T) {
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT} {
		t.Run(sig.String(), func(t *testing.T) {
			testRunRestoresDuringInject(t, sig)
		})
	}
}

func testRunRestoresDuringInject(t *testing.T, sig syscall.Signal) {
	t.Helper()
	root := t.TempDir()
	originals := make(map[string]string)
	write := func(rel, content string) {
		path := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		originals[rel] = content
	}

	// Enough candidates that the signal reliably lands mid-loop; the first
	// glob match (rule-0000.md) is injected after AGENTS.md, so the parent
	// can observe progress without racing the very first write.
	const ruleCount = 1200
	write("AGENTS.md", "# Agent rules\n")
	body := strings.Repeat("keep replies short and cite the file you read\n", 32)
	for i := 0; i < ruleCount; i++ {
		write(fmt.Sprintf(".claude/rules/rule-%04d.md", i), body)
	}
	firstRule := ".claude/rules/rule-0000.md"

	cmd := exec.Command(os.Args[0], "-test.run=TestRunRestoreChild$")
	cmd.Env = []string{
		"HC_RUN_DIR=" + root,
		"PATH=" + t.TempDir(), // no harness CLI on PATH: probes stay skipped
		"HOME=" + t.TempDir(), // no desktop-install markers: no probes either
		"TMPDIR=" + os.TempDir(),
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	deadline := time.Now().Add(20 * time.Second)
	for {
		data, err := os.ReadFile(filepath.Join(root, firstRule))
		if err == nil && bytes.Contains(data, []byte(canary.MarkerPrefix)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child never injected the first rule file: %v", err)
		}
		time.Sleep(2 * time.Millisecond)
	}

	if err := cmd.Process.Signal(sig); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		if !exitReflectsSignal(err, sig) {
			t.Fatalf("child exit %v does not reflect %s", err, sig)
		}
	case <-time.After(20 * time.Second):
		t.Fatalf("child did not exit after %s", sig)
	}

	for rel, want := range originals {
		got, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Errorf("%s: %v", rel, err)
			continue
		}
		if string(got) != want {
			t.Errorf("%s not restored after %s: got %q, want %q", rel, sig, got, want)
		}
	}
	if _, err := os.Stat(filepath.Join(root, ".harness-canary")); !os.IsNotExist(err) {
		t.Errorf("backup directory still present after %s: %v", sig, err)
	}
}

// TestRunRestoreChild is the subprocess body of the mid-inject tests: it runs
// the real CLI path from HC_RUN_DIR until a signal (armed before the inject
// loop) restores the files and exits.
func TestRunRestoreChild(t *testing.T) {
	dir := os.Getenv("HC_RUN_DIR")
	if dir == "" {
		t.Skip("subprocess body: HC_RUN_DIR not set")
	}
	if err := os.Chdir(dir); err != nil {
		os.Exit(3)
	}
	if err := run(io.Discard, runOptions{}); err != nil {
		os.Exit(3)
	}
}

// exitReflectsSignal accepts both ways a handled signal can surface: a normal
// exit with 128+signal (as observed on macOS) or a signalled wait status.
func exitReflectsSignal(err error, sig syscall.Signal) bool {
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return false
	}
	if exitErr.ExitCode() == 128+int(sig) {
		return true
	}
	ws, ok := exitErr.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled() && ws.Signal() == sig
}

// injectedSession builds a session over one AGENTS.md file in a temp repo,
// exactly as a real run holds it between inject and restore.
func injectedSession(t *testing.T) (string, *canary.Session, []string) {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("rules\n"), 0o644); err != nil {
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
	markers := sessionMarkers(session)
	if len(markers) != 1 {
		t.Fatalf("session markers = %v, want one", markers)
	}
	return root, session, markers
}

// TestVerifyAllRecalledMarkerIsLoaded pins the recall wiring: a successful
// probe plus a transcript that recalls the marker must yield a LOADED row
// with evidence — never a false red. Regression for the recalled Recall
// being shadowed inside verifyAll, which made every loaded file report
// NOT LOADED.
func TestVerifyAllRecalledMarkerIsLoaded(t *testing.T) {
	root, session, markers := injectedSession(t)

	adapter := &fakeHarness{
		recall: harness.Recall{
			Complete: true,
			Evidence: []scan.Evidence{{Marker: markers[0], Ref: "/fake/rollout.jsonl:1"}},
		},
	}
	rows := verifyAll(root, []harness.Adapter{adapter}, session, markers, time.Now())
	if len(rows) != 1 {
		t.Fatalf("got %d rows, want 1: %+v", len(rows), rows)
	}
	row := rows[0]
	if row.File != "AGENTS.md" {
		t.Errorf("row file = %q, want AGENTS.md", row.File)
	}
	if row.Status != report.StatusLoaded {
		t.Errorf("row = %+v, want status %q: a recalled marker must never read as not loaded", row, report.StatusLoaded)
	}
	if row.Evidence == "" {
		t.Errorf("row = %+v, want non-empty evidence", row)
	}
}

// TestVerifyAllFailuresDegradeToNotVerified keeps verifyAll's never-a-false-red
// contract: probe failure, unreadable store, and incomplete store all collapse
// to not-verified rows.
func TestVerifyAllFailuresDegradeToNotVerified(t *testing.T) {
	root, session, markers := injectedSession(t)

	cases := []struct {
		name    string
		adapter harness.Adapter
	}{
		{"probe fails", &fakeHarness{probeErr: errors.New("claude exited 1")}},
		{"recall error", &fakeHarness{recallErr: errors.New("store unreadable")}},
		{"incomplete store", &fakeHarness{recall: harness.Recall{Complete: false, Notes: []string{"no transcript store"}}}},
	}
	for _, tc := range cases {
		rows := verifyAll(root, []harness.Adapter{tc.adapter}, session, markers, time.Now())
		if len(rows) != 1 {
			t.Fatalf("%s: got %d rows, want 1", tc.name, len(rows))
		}
		if rows[0].Status != report.StatusNotVerified {
			t.Errorf("%s: row = %+v, want not-verified", tc.name, rows[0])
		}
	}
}
