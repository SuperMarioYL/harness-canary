package harness

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ClaudeCode is the Claude Code adapter.
//
//   - Instruction files: CLAUDE.md at the repo root, AGENTS.md (Claude Code
//     reads it too), and the .claude/ conventions — rules files and the
//     SKILL.md of every project skill. Skills are the conditionally-loaded
//     case the canary is for: a skill that the probe task never triggers is
//     reported red, which is exactly what a silent skip looks like.
//   - Headless probe: `claude -p <prompt>` with the working directory set to
//     the repo root — one-shot print mode, no session reuse.
//   - Transcripts: JSONL sessions at
//     ~/.claude/projects/<dash-encoded-cwd>/<session-uuid>.jsonl, where the
//     dash encoding replaces path separators and dots with dashes. A raw
//     marker grep over the JSONL lines is sufficient (plan §4).
type ClaudeCode struct {
	root string
}

// NewClaudeCode returns the Claude Code adapter for a run rooted at root.
func NewClaudeCode(root string) *ClaudeCode { return &ClaudeCode{root: root} }

func init() { Register(func(root string) Adapter { return NewClaudeCode(root) }) }

func (c *ClaudeCode) Name() string  { return "claudecode" }
func (c *ClaudeCode) Title() string { return "Claude Code" }

// Detect reports ready when the claude CLI is on PATH, cli-absent when only
// the ~/.claude desktop-install directory exists, absent otherwise.
func (c *ClaudeCode) Detect() Install { return detectInstall("claude", ".claude") }

func (c *ClaudeCode) ConfigPaths() []string {
	return []string{
		"CLAUDE.md",
		"AGENTS.md",
		".claude/rules/*.md",
		".claude/skills/*/SKILL.md",
	}
}

func (c *ClaudeCode) RunProbe(task ProbeTask) (ProbeResult, error) {
	args := []string{"-p", task.Prompt}
	out, duration, err := runProbeCmd("claude", args, c.root, ProbeTimeout)
	return ProbeResult{
		Harness:  c.Name(),
		CLIBin:   "claude",
		Args:     args,
		Dir:      c.root,
		Output:   out,
		Duration: duration,
	}, err
}

// ParseTranscript scans the Claude Code session store for the run's markers.
// The primary source is the project directory matching the dash-encoded cwd;
// when that directory does not exist (or the encoding drifts between CLI
// versions), every project directory is scanned, restricted to files written
// after since. Markers are fresh per run, so the wider fallback can never
// produce a false green.
func (c *ClaudeCode) ParseTranscript(markers []string, since time.Time) (Recall, error) {
	rec := Recall{Complete: true}
	if len(markers) == 0 {
		return rec, nil
	}
	home, err := userHomeDir()
	if err != nil {
		return rec, fmt.Errorf("locate claude transcript store: %w", err)
	}
	projects := filepath.Join(home, ".claude", "projects")

	projectDir := filepath.Join(projects, encodeClaudeProjectPath(c.root))
	if _, err := os.Stat(projectDir); err == nil {
		files, notes, ok := recentJSONLFiles(projectDir, since, isClaudeSession)
		rec.Notes = append(rec.Notes, notes...)
		rec.Complete = ok
		scanJSONLFiles(&rec, files, markers)
		return rec, nil
	}

	// Fallback: the encoded project directory is missing. Scan the whole
	// store — run-fresh markers keep this safe, and an absent store still
	// yields Complete == false so no red is trusted.
	files, notes, ok := recentJSONLFiles(projects, since, isClaudeSession)
	rec.Notes = append(rec.Notes, fmt.Sprintf("no project transcript dir for %s", abbreviateHome(projectDir)))
	rec.Notes = append(rec.Notes, notes...)
	rec.Complete = ok
	scanJSONLFiles(&rec, files, markers)
	return rec, nil
}

var _ Adapter = (*ClaudeCode)(nil)

// encodeClaudeProjectPath renders an absolute cwd the way Claude Code names
// its per-project transcript directories: path separators and dots become
// dashes ("/Users/me/my.repo" → "-Users-me-my-repo"); every other character
// is kept as is.
func encodeClaudeProjectPath(root string) string {
	replacer := strings.NewReplacer("/", "-", string(filepath.Separator), "-", ".", "-")
	return replacer.Replace(root)
}

// isClaudeSession matches session transcript files (<session-uuid>.jsonl).
func isClaudeSession(d fs.DirEntry) bool {
	return strings.HasSuffix(d.Name(), ".jsonl")
}
