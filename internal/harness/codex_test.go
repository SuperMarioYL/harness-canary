package harness

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// withCodexOnPath installs a fake `codex` CLI that records how it was called.
func withCodexOnPath(t *testing.T, body string) {
	t.Helper()
	binDir := t.TempDir()
	writeExecutable(t, filepath.Join(binDir, "codex"), "#!/bin/sh\n"+body)
	t.Setenv("PATH", binDir)
}

func TestCodexDetectUsesDesktopFallback(t *testing.T) {
	home := withFakeHome(t)
	t.Setenv("PATH", t.TempDir())
	if got := NewCodex(t.TempDir()).Detect(); got.State != NotInstalled {
		t.Errorf("no .codex dir: got %+v, want NotInstalled", got)
	}
	if err := os.MkdirAll(filepath.Join(home, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := NewCodex(t.TempDir()).Detect(); got.State != CLIMissing {
		t.Errorf(".codex dir without CLI: got %+v, want CLIMissing", got)
	}
}

func TestCodexConfigPaths(t *testing.T) {
	got := NewCodex(t.TempDir()).ConfigPaths()
	if len(got) != 1 || got[0] != "AGENTS.md" {
		t.Errorf("ConfigPaths() = %v, want [AGENTS.md]", got)
	}
}

func TestCodexRunProbe(t *testing.T) {
	root := t.TempDir()
	withCodexOnPath(t, "echo \"cwd:$(pwd)\"\necho \"args:$*\"\n")

	res, err := NewCodex(root).RunProbe(ProbeTask{
		Prompt: DefaultProbePrompt,
		Expect: []string{"HCANARY-11112222"},
	})
	if err != nil {
		t.Fatalf("probe failed: %v", err)
	}
	if res.Harness != "codex" || res.CLIBin != "codex" {
		t.Errorf("probe identity wrong: %+v", res)
	}
	if res.Dir != root {
		t.Errorf("probe ran in %q, want repo root %q", res.Dir, root)
	}
	if !strings.Contains(res.Output, "cwd:"+root) {
		t.Errorf("probe cwd wrong, output: %q", res.Output)
	}
	if !strings.Contains(res.Output, "args:exec --skip-git-repo-check "+DefaultProbePrompt) {
		t.Errorf("probe args wrong, output: %q", res.Output)
	}
	if res.Duration <= 0 {
		t.Errorf("duration not recorded: %v", res.Duration)
	}
}

func TestCodexRunProbeFailure(t *testing.T) {
	withCodexOnPath(t, "echo boom >&2\nexit 3\n")
	_, err := NewCodex(t.TempDir()).RunProbe(ProbeTask{Prompt: "p"})
	if err == nil {
		t.Fatal("expected probe error")
	}
	if !strings.Contains(err.Error(), "exit status 3") || !strings.Contains(err.Error(), "boom") {
		t.Errorf("error should carry exit status and output tail, got: %v", err)
	}
}

func TestCodexParseTranscript(t *testing.T) {
	home := withFakeHome(t)
	root := t.TempDir()
	m := "HCANARY-1234abcd"
	other := "HCANARY-56789012"

	sessions := filepath.Join(home, ".codex", "sessions", "2026", "09", "24")
	if err := os.MkdirAll(sessions, 0o755); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(sessions, "rollout-2026-09-24T10-00-00-abc.jsonl")
	content := "{\"role\":\"user\",\"content\":\"" + DefaultProbePrompt + "\"}\n" +
		"{\"role\":\"assistant\",\"content\":\"" + m + " 3 files\"}\n" +
		"also mentions " + m + " again\n"
	if err := os.WriteFile(fresh, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(sessions, "rollout-2026-09-24T08-00-00-old.jsonl")
	if err := os.WriteFile(stale, []byte("stale "+other+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	staleTime := time.Now().Add(-3 * time.Hour)
	if err := os.Chtimes(stale, staleTime, staleTime); err != nil {
		t.Fatal(err)
	}

	recall, err := NewCodex(root).ParseTranscript([]string{m, other}, time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if !recall.Complete {
		t.Errorf("recall should be complete: %+v", recall)
	}
	var hits []string
	for _, ev := range recall.Evidence {
		if ev.Marker != m {
			t.Errorf("unexpected marker %q from stale file", ev.Marker)
			continue
		}
		hits = append(hits, ev.Ref)
	}
	if len(hits) != 2 || !strings.HasSuffix(hits[0], "rollout-2026-09-24T10-00-00-abc.jsonl:2") {
		t.Errorf("evidence refs = %v, want line refs from the fresh rollout", hits)
	}
	if len(recall.Sources) != 1 || !strings.HasSuffix(recall.Sources[0], "rollout-2026-09-24T10-00-00-abc.jsonl") {
		t.Errorf("sources = %v, want only the fresh rollout", recall.Sources)
	}
}

func TestCodexParseTranscriptNoStore(t *testing.T) {
	withFakeHome(t)
	recall, err := NewCodex(t.TempDir()).ParseTranscript([]string{"HCANARY-1234abcd"}, time.Now())
	if err != nil {
		t.Fatalf("missing store must not be an error: %v", err)
	}
	if recall.Complete || len(recall.Evidence) != 0 || len(recall.Notes) != 1 {
		t.Errorf("missing store should be incomplete with a note: %+v", recall)
	}
}
