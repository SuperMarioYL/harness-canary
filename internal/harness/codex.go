package harness

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"time"
)

// Codex is the OpenAI Codex CLI adapter.
//
//   - Instruction files: AGENTS.md at the repo root (the Codex convention;
//     the user-level ~/.codex/AGENTS.md is deliberately not injected into).
//   - Headless probe: `codex exec --skip-git-repo-check <prompt>` with the
//     working directory set to the repo root (--skip-git-repo-check keeps
//     non-git demo repos working).
//   - Transcripts: JSONL rollouts at ~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl;
//     a raw marker grep over the rollout lines is sufficient.
type Codex struct {
	root string
}

// NewCodex returns the Codex adapter for a run rooted at root.
func NewCodex(root string) *Codex { return &Codex{root: root} }

func (c *Codex) Name() string  { return "codex" }
func (c *Codex) Title() string { return "Codex" }

// Detect reports ready when the codex CLI is on PATH, cli-absent when only
// the ~/.codex desktop-install directory exists, absent otherwise.
func (c *Codex) Detect() Install { return detectInstall("codex", ".codex") }

func (c *Codex) ConfigPaths() []string { return []string{"AGENTS.md"} }

func (c *Codex) RunProbe(task ProbeTask) (ProbeResult, error) {
	args := []string{"exec", "--skip-git-repo-check", task.Prompt}
	out, duration, err := runProbeCmd("codex", args, c.root, ProbeTimeout)
	return ProbeResult{
		Harness:  c.Name(),
		CLIBin:   "codex",
		Args:     args,
		Dir:      c.root,
		Output:   out,
		Duration: duration,
	}, err
}

// ParseTranscript scans the codex rollout store, newest sessions first and
// restricted to files written after since, stopping as soon as every marker
// has been recalled.
func (c *Codex) ParseTranscript(markers []string, since time.Time) (Recall, error) {
	rec := Recall{Complete: true}
	if len(markers) == 0 {
		return rec, nil
	}
	home, err := userHomeDir()
	if err != nil {
		return rec, fmt.Errorf("locate codex transcript store: %w", err)
	}
	store := filepath.Join(home, ".codex", "sessions")
	files, notes, ok := recentJSONLFiles(store, since, func(d fs.DirEntry) bool {
		return strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), ".jsonl")
	})
	rec.Notes = append(rec.Notes, notes...)
	rec.Complete = ok
	scanJSONLFiles(&rec, files, markers)
	return rec, nil
}

var _ Adapter = (*Codex)(nil)
