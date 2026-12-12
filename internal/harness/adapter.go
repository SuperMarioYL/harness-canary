// Package harness quarantines every piece of harness-specific knowledge —
// install detection, instruction-file conventions, headless probe
// invocation, and transcript locations — behind the Adapter interface. The
// rest of the program (cli, canary, scan, report) stays harness-agnostic;
// adding a harness means adding one file here.
//
// Binary-absent is a first-class Detect outcome: codex and zcode are often
// desktop/IDE installs with no CLI on PATH. Such a harness gets no probe and
// its rows are reported as an explicit "not verified" — never a crash, never
// a false red.
package harness

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/SuperMarioYL/harness-canary/internal/canary"
	"github.com/SuperMarioYL/harness-canary/internal/report"
	"github.com/SuperMarioYL/harness-canary/internal/scan"
)

// ProbeTimeout bounds one headless probe run. The probe is a trivial one-shot
// question; a harness that cannot answer within two minutes has no useful
// verdict anyway.
const ProbeTimeout = 120 * time.Second

// DefaultProbePrompt is the headless one-shot task from the plan. It is
// deliberately fixed text and must NEVER contain canary markers: the probe
// prompt itself is recorded in the transcript, so a marker in it would make
// every harness look green. The only path for markers into the transcript is
// the canary rule injected into the instruction files.
const DefaultProbePrompt = "How many Go files are in this repo? Answer in one line."

// Adapter is one coding-agent harness. All methods are safe to call in
// sequence for a single run; implementations hold no mutable state.
type Adapter interface {
	// Name is the stable lowercase id used for --harness filtering.
	Name() string
	// Title is the display name used in reports.
	Title() string
	// Detect reports whether the harness is installed and whether its CLI
	// can run a headless probe.
	Detect() Install
	// ConfigPaths returns the repo-relative instruction-file candidates the
	// harness reads. Glob patterns (as in path/filepath.Glob) are allowed.
	// Only repo-local files are listed; global user-level files are not
	// injected into by a run.
	ConfigPaths() []string
	// RunProbe runs one headless one-shot probe task with the harness CLI in
	// the repo root. A non-nil error means the probe produced no usable run
	// (missing CLI, timeout, non-zero exit); the caller reports not-verified
	// rows in that case.
	RunProbe(task ProbeTask) (ProbeResult, error)
	// ParseTranscript checks marker recall over the harness's own transcript
	// store. Markers are fresh per run, so implementations only need to
	// cover transcripts written after since (zero time: no recency filter).
	// A nil error with recall.Complete == false means the store could not be
	// read end to end; the caller must then report not-verified rows instead
	// of trusting reds.
	ParseTranscript(markers []string, since time.Time) (Recall, error)
}

// CLIState distinguishes the three install outcomes Detect can report.
type CLIState string

const (
	// CLIReady: the harness CLI binary is on PATH and can be probed.
	CLIReady CLIState = "ready"
	// CLIMissing: the harness is installed (its home directories exist) but
	// has no CLI binary on PATH — a desktop install. The probe is skipped
	// and rows are reported as not verified.
	CLIMissing CLIState = "cli-absent"
	// NotInstalled: no trace of the harness on this machine.
	NotInstalled CLIState = "absent"
)

// Install is the Detect outcome for one harness.
type Install struct {
	State  CLIState
	CLIBin string // resolved binary path when State == CLIReady
	Detail string // one-line human explanation, reused as the not-verified note
}

// Probeable reports whether a headless probe can run.
func (i Install) Probeable() bool { return i.State == CLIReady }

// ProbeTask is one headless probe. Prompt is fixed marker-free text; Expect
// lists the markers the transcript must recall (for records and JSON output).
type ProbeTask struct {
	Prompt string
	Expect []string
}

// ProbeResult records how the probe was invoked and what it printed. Output
// is the tail of the combined command output, bounded for reports.
type ProbeResult struct {
	Harness  string
	CLIBin   string
	Args     []string
	Dir      string
	Output   string
	Duration time.Duration
}

// Recall is the transcript-recall outcome for one harness. Evidence may be
// partial when Complete is false — positive hits are still trustworthy, but
// an absent marker must then NOT be read as a red.
type Recall struct {
	Evidence []scan.Evidence
	Sources  []string // transcript sources that were scanned
	Notes    []string // human-readable diagnostics (store absent, read errors)
	Complete bool     // true when the store was read end to end
}

// Constructors are collected here so new adapters self-register from their
// own file (e.g. the Claude Code adapter calls Register in an init func) and
// All stays complete without editing this file.
var adapterCtors []func(root string) Adapter

// Register adds an adapter constructor to All's output.
func Register(ctor func(root string) Adapter) {
	adapterCtors = append(adapterCtors, ctor)
}

// All returns every known adapter for a run rooted at root, in stable order
// (by Name) so reports and dry-run plans do not shuffle between runs.
func All(root string) []Adapter {
	adapters := []Adapter{NewCodex(root), NewZCode(root)}
	for _, ctor := range adapterCtors {
		adapters = append(adapters, ctor(root))
	}
	sort.Slice(adapters, func(i, j int) bool { return adapters[i].Name() < adapters[j].Name() })
	return adapters
}

// Names returns the stable adapter ids, in the same stable order as All.
func Names() []string {
	names := make([]string, 0, len(All("")))
	for _, a := range All("") {
		names = append(names, a.Name())
	}
	return names
}

// Candidates expands every adapter's ConfigPaths patterns against root and
// returns the deduplicated repo-relative files a canary run would consider.
// Patterns without glob metacharacters are kept even when the file does not
// exist (the dry-run plan reports them as missing); glob patterns that match
// nothing are dropped.
func Candidates(root string, adapters []Adapter) []string {
	var out []string
	seen := make(map[string]bool)
	for _, a := range adapters {
		for _, pattern := range a.ConfigPaths() {
			if hasGlobMeta(pattern) {
				matches, err := filepath.Glob(filepath.Join(root, pattern))
				if err != nil || len(matches) == 0 {
					continue
				}
				for _, m := range matches {
					rel, err := filepath.Rel(root, m)
					if err != nil {
						rel = m
					}
					if !seen[rel] {
						seen[rel] = true
						out = append(out, rel)
					}
				}
				continue
			}
			if !seen[pattern] {
				seen[pattern] = true
				out = append(out, pattern)
			}
		}
	}
	return out
}

func hasGlobMeta(pattern string) bool {
	return strings.ContainsAny(pattern, "*?[")
}

// Evaluate renders one harness's verdict rows from the run's canary records
// and the harness's transcript recall: one row per injectable file. Records
// without a marker and without a note are missing files and are skipped; a
// record without a marker but with a note (a symlink the run refused to touch)
// becomes an explicit not-verified row, never a silently dropped file.
//
// verified must be true only when the probe ran AND the recall is
// trustworthy (recall.Complete, no scan error). When verified is false every
// row collapses to not-verified with note — the plan's degrade rule: binary
// absence, probe failure, or an unreadable store is never a false red.
func Evaluate(root, title string, verified bool, note string, records []canary.Record, recall Recall) []report.Row {
	refByMarker := make(map[string]string, len(recall.Evidence))
	for _, ev := range recall.Evidence {
		if _, ok := refByMarker[ev.Marker]; !ok {
			refByMarker[ev.Marker] = ev.Ref
		}
	}
	var rows []report.Row
	for _, rec := range records {
		if rec.MarkerID == "" && rec.Note == "" {
			continue // missing file: nothing to verify
		}
		rel, err := filepath.Rel(root, rec.Path)
		if err != nil {
			rel = rec.Path
		}
		row := report.Row{Harness: title, File: rel}
		switch {
		case rec.MarkerID == "":
			row.Status = report.StatusNotVerified
			row.Note = rec.Note
		case !verified:
			row.Status = report.StatusNotVerified
			row.Note = note
		default:
			if ref, ok := refByMarker[rec.MarkerID]; ok {
				row.Status = report.StatusLoaded
				row.Evidence = ref
			} else {
				row.Status = report.StatusNotLoaded
			}
		}
		rows = append(rows, row)
	}
	return rows
}

// userHomeDir is a seam so tests can point adapters at a fake home directory.
var userHomeDir = os.UserHomeDir

// detectInstall implements the shared Detect logic: CLI on PATH wins;
// otherwise any of homeMarkers under the user's home directory proves a
// desktop install (CLI absent); otherwise the harness is not installed.
func detectInstall(cli string, homeMarkers ...string) Install {
	if bin, err := exec.LookPath(cli); err == nil {
		return Install{
			State:  CLIReady,
			CLIBin: bin,
			Detail: fmt.Sprintf("%s CLI on PATH at %s", cli, bin),
		}
	}
	if home, err := userHomeDir(); err == nil {
		for _, marker := range homeMarkers {
			if _, err := os.Stat(filepath.Join(home, marker)); err == nil {
				return Install{
					State:  CLIMissing,
					Detail: fmt.Sprintf("%s installed without a %s CLI on PATH (desktop install) — probe skipped, not verified", marker, cli),
				}
			}
		}
	}
	return Install{State: NotInstalled, Detail: fmt.Sprintf("%s not installed", cli)}
}

// abbreviateHome shortens an absolute path under the user's home directory
// to a "~/" prefix for display.
func abbreviateHome(p string) string {
	home, err := userHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if strings.HasPrefix(p, home+string(filepath.Separator)) {
		return "~" + p[len(home):]
	}
	return p
}

// probeWaitDelay bounds how long Wait may block on stdout/stderr pipes after
// the direct child has exited or been killed. A harness CLI can leave a
// descendant (sandbox or daemon helper) holding the pipe write end; without
// this bound Wait would outlive ProbeTimeout for as long as that descendant
// lives.
const probeWaitDelay = 5 * time.Second

// runProbeCmd executes one headless CLI probe in dir with a hard timeout,
// capturing the tail of the combined output. Stdin is /dev/null so an
// interactive prompt can never hang the run. WaitDelay keeps inherited pipes
// from extending the run past the deadline; an expired context or an
// abandoned pipe set is reported with the same timeout error, never as a
// successful probe.
func runProbeCmd(bin string, args []string, dir string, timeout time.Duration) (output string, duration time.Duration, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	cmd.WaitDelay = probeWaitDelay
	tail := &tailBuffer{limit: 16 << 10}
	cmd.Stdout = tail
	cmd.Stderr = tail

	start := time.Now()
	runErr := cmd.Run()
	duration = time.Since(start)
	out := tail.String()
	if runErr == nil {
		if ctx.Err() != nil {
			return out, duration, fmt.Errorf("probe timed out after %s", timeout)
		}
		return out, duration, nil
	}
	if ctx.Err() != nil || errors.Is(runErr, exec.ErrWaitDelay) {
		return out, duration, fmt.Errorf("probe timed out after %s", timeout)
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return out, duration, fmt.Errorf("probe exited with %v; output: %s", exitErr, out)
	}
	return out, duration, fmt.Errorf("run %s: %w", bin, runErr)
}

// tailBuffer keeps only the last limit bytes of everything written to it.
type tailBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.buf.Write(p)
	if t.buf.Len() > 2*t.limit {
		keep := t.buf.Bytes()[t.buf.Len()-t.limit:]
		t.buf.Reset()
		t.buf.Write(append([]byte(nil), keep...))
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	b := t.buf.Bytes()
	if len(b) > t.limit {
		b = b[len(b)-t.limit:]
	}
	return string(b)
}

// recentJSONLFiles lists transcript JSONL files under root that were modified
// at or after since (all files when since is zero, with a one-minute slack
// for filesystem mtime granularity), newest first. match filters entries by
// directory entry. A missing root is not an error: it yields no files, a
// note, and ok == false. Walk or stat failures are recorded as notes and
// clear ok, so callers keep Complete false and never trust a red.
func recentJSONLFiles(root string, since time.Time, match func(d fs.DirEntry) bool) (files []string, notes []string, ok bool) {
	if _, err := os.Stat(root); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, []string{fmt.Sprintf("no transcript store at %s", abbreviateHome(root))}, false
		}
		return nil, []string{fmt.Sprintf("cannot access %s: %v", abbreviateHome(root), err)}, false
	}
	ok = true
	cutoff := since
	if !since.IsZero() {
		cutoff = since.Add(-time.Minute)
	}
	type dated struct {
		path  string
		mtime time.Time
	}
	var found []dated
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			notes = append(notes, fmt.Sprintf("cannot read %s: %v", abbreviateHome(p), err))
			ok = false
			return fs.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if !match(d) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			notes = append(notes, fmt.Sprintf("cannot stat %s: %v", abbreviateHome(p), err))
			ok = false
			return nil
		}
		if !cutoff.IsZero() && info.ModTime().Before(cutoff) {
			return nil
		}
		found = append(found, dated{p, info.ModTime()})
		return nil
	})
	if err != nil {
		notes = append(notes, fmt.Sprintf("walk %s: %v", abbreviateHome(root), err))
		ok = false
	}
	sort.Slice(found, func(i, j int) bool { return found[i].mtime.After(found[j].mtime) })
	files = make([]string, len(found))
	for i, f := range found {
		files[i] = f.path
	}
	return files, notes, ok
}

// scanJSONLFiles streams each file line by line into recall evidence,
// referencing hits as "<path>:<line>". It stops as soon as every marker has
// at least one hit — markers are fresh per run, so the newest files decide
// the verdict and a full multi-gigabyte store is never read when a green is
// already proven. A read error on an individual file is recorded as a note
// and clears Complete: the store was not read end to end, so an absent marker
// must degrade to not-verified instead of a trusted red. The early stop is
// safe either way — every marker is already proven, so no red is at risk.
func scanJSONLFiles(rec *Recall, files []string, markers []string) {
	found := make(map[string]bool, len(markers))
	for _, m := range markers {
		found[m] = false
	}
	allFound := func() bool {
		for _, hit := range found {
			if !hit {
				return false
			}
		}
		return true
	}
	for _, path := range files {
		if allFound() {
			return
		}
		rec.Sources = append(rec.Sources, path)
		evidence, err := scanJSONLFile(path, markers)
		if err != nil {
			rec.Notes = append(rec.Notes, fmt.Sprintf("cannot scan %s: %v", abbreviateHome(path), err))
			rec.Complete = false
			continue
		}
		rec.Evidence = append(rec.Evidence, evidence...)
		for _, ev := range evidence {
			found[ev.Marker] = true
		}
	}
}

// scanJSONLFile scans one JSONL transcript file line by line. Long lines
// (message records can be megabytes) are accumulated without a fixed cap so
// a marker beyond the buffer size is still seen.
func scanJSONLFile(path string, markers []string) ([]scan.Evidence, error) {
	needles := scan.Needles(markers)
	if len(needles) == 0 {
		return nil, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r := bufio.NewReaderSize(f, 256<<10)
	var evs []scan.Evidence
	for lineNo := 1; ; lineNo++ {
		line, err := readLine(r)
		if len(line) > 0 {
			for _, needle := range needles {
				if bytes.Contains(line, needle) {
					evs = append(evs, scan.Evidence{
						Marker: string(needle),
						Ref:    fmt.Sprintf("%s:%d", path, lineNo),
					})
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return evs, nil
			}
			return evs, err
		}
	}
}

// readLine returns the next line without its newline. When the line exceeds
// the reader's buffer it accumulates chunks until the real newline (or EOF).
func readLine(r *bufio.Reader) ([]byte, error) {
	line, err := r.ReadSlice('\n')
	if err == bufio.ErrBufferFull {
		var buf bytes.Buffer
		buf.Write(line)
		for err == bufio.ErrBufferFull {
			line, err = r.ReadSlice('\n')
			buf.Write(line)
		}
		line = buf.Bytes()
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return line, err
	}
	return bytes.TrimSuffix(line, []byte("\n")), err
}
