package canary

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// TestRestoreOnSignalRestoresOnTerm proves the crash-safety contract end to
// end: a child process (this test binary re-run with an env gate) injects a
// canary block and arms RestoreOnSignal; the parent sends SIGTERM and then
// verifies the instruction file came back byte-for-byte and the backup
// directory was removed. The subprocess indirection is required because
// RestoreOnSignal ends in os.Exit.
func TestRestoreOnSignalRestoresOnTerm(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "AGENTS.md")
	original := "# Rules\n\nKeep replies short.\n"
	if err := os.WriteFile(file, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=TestRestoreOnSignalChild$")
	cmd.Env = append(os.Environ(), "HC_RESTORE_DIR="+dir)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	}()

	// Wait until the child has injected its canary block.
	deadline := time.Now().Add(15 * time.Second)
	for {
		data, err := os.ReadFile(file)
		if err == nil && bytes.Contains(data, []byte(MarkerPrefix)) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("child never injected a canary block; file: %s", data)
		}
		time.Sleep(20 * time.Millisecond)
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		// RestoreOnSignal exits 128+SIGTERM; macOS reports a handled signal
		// as a normal exit with that code, Linux as Signaled.
		var exitErr *exec.ExitError
		if !asExitError(err, &exitErr) {
			t.Fatalf("child exited with %v, want SIGTERM handling", err)
		}
		if code := exitErr.ExitCode(); code != 128+int(syscall.SIGTERM) {
			ws, ok := exitErr.Sys().(syscall.WaitStatus)
			if !ok || !ws.Signaled() || ws.Signal() != syscall.SIGTERM {
				t.Fatalf("child exit does not reflect SIGTERM: code=%d err=%v", code, exitErr)
			}
		}
	case <-time.After(15 * time.Second):
		t.Fatal("child did not exit after SIGTERM")
	}

	restored, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(restored, []byte(original)) {
		t.Fatalf("file not restored after SIGTERM:\n got %q\nwant %q", restored, original)
	}
	if _, err := os.Stat(filepath.Join(dir, ".harness-canary")); !os.IsNotExist(err) {
		t.Fatalf("backup directory still present after SIGTERM: %v", err)
	}
}

// TestRestoreOnSignalChild is the subprocess body of the test above. It
// never returns normally: it blocks until the parent's SIGTERM reaches the
// RestoreOnSignal handler, which restores and exits 128+15.
func TestRestoreOnSignalChild(t *testing.T) {
	dir := os.Getenv("HC_RESTORE_DIR")
	if dir == "" {
		t.Skip("subprocess body: HC_RESTORE_DIR not set")
	}
	plan, err := NewPlan(dir, []string{"AGENTS.md"}, Options{})
	if err != nil {
		os.Exit(3)
	}
	session, err := plan.Execute()
	if err != nil {
		_ = session.Restore()
		os.Exit(3)
	}
	session.RestoreOnSignal()
	<-make(chan struct{}) // block until the parent's signal fires the restore
}

func asExitError(err error, target **exec.ExitError) bool {
	if err == nil {
		return false
	}
	if e, ok := err.(*exec.ExitError); ok {
		*target = e
		return true
	}
	return false
}
