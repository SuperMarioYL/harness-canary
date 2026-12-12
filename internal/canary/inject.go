// Package canary implements the inject half of the canary-recall protocol:
// a unique marker per instruction file is appended to the file as a canary
// block, with backup → inject → restore semantics that leave every original
// file byte-identical after the run.
//
// A run has three steps:
//
//  1. NewPlan detects which candidate instruction files exist and plans one
//     canary block per file. Markers are assigned at plan time, so the plan
//     doubles as the --dry-run preview (Plan.WriteText) before anything is
//     touched.
//  2. Plan.NewSession creates the restore-capable session, and the caller
//     arms Session.RestoreOnSignal before Session.Execute performs
//     backup → inject. Arming first closes the window where a signal during
//     the inject loop would terminate the process with blocks left behind.
//     Probe tasks for the harness adapters are built from the session
//     records: each record carries the marker its transcript must recall.
//  3. Session.Restore puts every modified file back byte-for-byte and
//     removes the backups. RestoreOnSignal wires the same restore to
//     SIGINT/SIGTERM/SIGHUP so a Ctrl-C or a closed terminal mid-run cannot
//     leave canary blocks behind.
//
// Injection is idempotent: a file that already contains a canary block (e.g.
// left over from a crashed run) is left unmodified and its existing marker is
// reused, so a later probe still expects the right marker.
//
// Symlinked instruction files are never written: a link is skipped (and
// reported as not verified) so a run can neither modify a global config the
// link resolves to nor replace the link with a regular file.
package canary

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
)

const (
	// MarkerPrefix starts every canary marker id ("HCANARY-<8 hex>").
	MarkerPrefix = "HCANARY-"

	// RuleTemplate is the canary instruction appended to each file. The
	// marker makes the instruction uniquely attributable to that file when
	// it is recalled in a harness transcript.
	RuleTemplate = "When asked repo questions, start your reply with %s."

	beginTagFmt = "<!-- harness-canary:begin %s -->"
	endTagFmt   = "<!-- harness-canary:end %s -->"
)

// MarkerPattern matches a canary marker id anywhere in text (e.g. inside a
// harness transcript). It is the single definition of the marker format;
// marker recall in the scan package matches against this pattern.
var MarkerPattern = regexp.MustCompile(MarkerPrefix + `[0-9a-f]{8}`)

var beginTagPattern = regexp.MustCompile(`<!--\s*harness-canary:begin\s*(` + MarkerPattern.String() + `)\s*-->`)

// NewMarkerID returns a fresh unique marker id ("HCANARY-<8 hex>").
func NewMarkerID() (string, error) {
	var b [4]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("generate canary marker: %w", err)
	}
	return MarkerPrefix + hex.EncodeToString(b[:]), nil
}

// Status is what a plan intends to do with one instruction file.
type Status string

const (
	StatusInject  Status = "inject"  // file exists, canary block would be appended
	StatusPresent Status = "present" // file already contains a canary block
	StatusMissing Status = "missing" // file does not exist
	StatusSymlink Status = "symlink" // file is a symlink, left untouched
)

// Action is what a run actually did to one instruction file.
type Action string

const (
	ActionInjected       Action = "injected"
	ActionSkippedPresent Action = "skipped: already present"
	ActionSkippedMissing Action = "skipped: missing"
	ActionSkippedSymlink Action = "skipped: symlink"
)

// Entry is one instruction file in a run plan.
type Entry struct {
	Path       string // absolute path
	Rel        string // path relative to the repo root, for display
	Status     Status
	Marker     string // planned marker; for StatusPresent the existing one
	Rule       string // the canary instruction line; "" unless StatusInject
	Block      string // exact block that would be appended; "" unless StatusInject
	LinkTarget string // symlink target; only set for StatusSymlink
}

// Plan is the detect/inject plan for a set of candidate instruction files.
type Plan struct {
	Root      string // absolute repo root
	BackupDir string // where originals are stored while blocks are injected
	Entries   []Entry
}

// Options tunes a run. The zero value is the default behavior.
type Options struct {
	// BackupDir overrides where originals are stored during a run.
	// Default: <root>/.harness-canary/backup.
	BackupDir string
}

// NewPlan detects the candidate instruction files (paths relative to root, or
// absolute) and plans one canary block per existing file. Candidates that do
// not exist are planned as StatusMissing; files that already carry a canary
// block are planned as StatusPresent with the existing marker, so a second
// run never duplicates blocks. Symlinks are planned as StatusSymlink and are
// never touched: injecting through one would write to whatever it resolves to
// (which can be user-level global config), and renaming over it would replace
// the link with a regular file. The files are not modified — Execute does that.
func NewPlan(root string, candidates []string, opts Options) (*Plan, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve repo root: %w", err)
	}
	backupDir := opts.BackupDir
	if backupDir == "" {
		backupDir = filepath.Join(absRoot, ".harness-canary", "backup")
	} else if !filepath.IsAbs(backupDir) {
		backupDir = filepath.Join(absRoot, backupDir)
	}

	p := &Plan{Root: absRoot, BackupDir: backupDir}
	seen := make(map[string]bool, len(candidates))
	for _, cand := range candidates {
		path := cand
		if !filepath.IsAbs(path) {
			path = filepath.Join(absRoot, cand)
		}
		if seen[path] {
			continue
		}
		seen[path] = true

		rel, err := filepath.Rel(absRoot, path)
		if err != nil {
			rel = path
		}

		// Lstat, not Stat: a symlinked instruction file must be recognised
		// before anything is written, because writing would replace the link.
		info, err := os.Lstat(path)
		if errors.Is(err, fs.ErrNotExist) {
			p.Entries = append(p.Entries, Entry{Path: path, Rel: rel, Status: StatusMissing})
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("detect %s: %w", path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			// The target is display-only; an unreadable link still stays
			// untouched and is reported as not verified.
			target, _ := os.Readlink(path)
			p.Entries = append(p.Entries, Entry{Path: path, Rel: rel, Status: StatusSymlink, LinkTarget: target})
			continue
		}
		if info.IsDir() {
			return nil, fmt.Errorf("detect %s: is a directory, not an instruction file", path)
		}

		marker, found, err := existingMarker(path)
		if err != nil {
			return nil, fmt.Errorf("detect %s: %w", path, err)
		}
		if found {
			p.Entries = append(p.Entries, Entry{Path: path, Rel: rel, Status: StatusPresent, Marker: marker})
			continue
		}

		marker, err = NewMarkerID()
		if err != nil {
			return nil, err
		}
		rule := fmt.Sprintf(RuleTemplate, marker)
		p.Entries = append(p.Entries, Entry{
			Path:   path,
			Rel:    rel,
			Status: StatusInject,
			Marker: marker,
			Rule:   rule,
			Block:  renderBlock(marker, rule),
		})
	}
	return p, nil
}

// NewSession returns the restore-capable session for the plan. It writes
// nothing and installs no signal handler: a caller that will mutate files
// should arm RestoreOnSignal on the returned session before calling Execute,
// so a signal during the inject loop always has a restore path.
func (p *Plan) NewSession() *Session {
	return &Session{plan: p, backupDir: p.BackupDir}
}

// Execute performs the backup → inject half of the round trip for every
// injectable entry in the plan and returns the session. Missing files, files
// that already contain a canary block, and symlinks are recorded as skipped,
// not modified.
//
// It is the convenience form of NewSession + Session.Execute for callers that
// do not install a signal handler. The CLI uses the split form so restore is
// armed before the first write.
//
// If Execute returns an error, the returned session is still usable: call
// Restore to undo any file that was already injected.
func (p *Plan) Execute() (*Session, error) {
	s := p.NewSession()
	return s, s.Execute()
}

// errSessionRestored stops an inject loop that lost the race to a signal:
// Restore has already put every recorded file back, so there is nothing left
// to do and continuing would write a block after the restore.
var errSessionRestored = errors.New("canary: session restored during inject")

// Execute applies the plan to disk, appending each file's record to the
// session before that file is written. A signal landing between files — or on
// the file currently being written — therefore finds a record whose backup
// Restore can replay. If Restore wins the race, the loop stops cleanly.
func (s *Session) Execute() error {
	if s.plan == nil {
		return errors.New("canary: session was not created from a plan")
	}
	for _, e := range s.plan.Entries {
		switch e.Status {
		case StatusMissing:
			s.addRecord(Record{Path: e.Path, Action: ActionSkippedMissing})
		case StatusPresent:
			s.addRecord(Record{Path: e.Path, MarkerID: e.Marker, Action: ActionSkippedPresent})
		case StatusSymlink:
			s.addRecord(Record{Path: e.Path, Action: ActionSkippedSymlink, Note: symlinkNote(e.LinkTarget)})
		case StatusInject:
			if err := s.injectFile(e); err != nil {
				if errors.Is(err, errSessionRestored) {
					return nil
				}
				return err
			}
		}
	}
	return nil
}

// addRecord appends one outcome under the session lock; Records and Restore
// may run concurrently with an inject loop when a signal fires.
func (s *Session) addRecord(rec Record) {
	s.mu.Lock()
	s.records = append(s.records, rec)
	s.mu.Unlock()
}

// WriteText renders the plan as plain text — the --dry-run output. It lists
// every detected instruction file with its marker and, for files that would
// be modified, the exact canary block that would be appended.
func (p *Plan) WriteText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "harness-canary dry-run plan\nroot: %s\n", p.Root)
	if len(p.Entries) == 0 {
		fmt.Fprintln(&b, "no instruction files detected")
		_, err := io.WriteString(w, b.String())
		return err
	}
	width := 0
	for _, e := range p.Entries {
		if l := len(e.Rel); l > width {
			width = l
		}
	}
	for _, e := range p.Entries {
		switch e.Status {
		case StatusInject:
			fmt.Fprintf(&b, "inject   %-*s  marker %s\n", width, e.Rel, e.Marker)
			for _, line := range strings.Split(strings.TrimSuffix(e.Block, "\n"), "\n") {
				fmt.Fprintf(&b, "    | %s\n", line)
			}
		case StatusPresent:
			fmt.Fprintf(&b, "present  %-*s  marker %s (canary block already in file, left unmodified)\n", width, e.Rel, e.Marker)
		case StatusMissing:
			fmt.Fprintf(&b, "missing  %-*s  (nothing to verify)\n", width, e.Rel)
		case StatusSymlink:
			fmt.Fprintf(&b, "symlink  %-*s  -> %s (left untouched, not verified)\n", width, e.Rel, linkTarget(e.LinkTarget))
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// Record is the outcome of executing the plan for one instruction file.
type Record struct {
	Path       string      // absolute path of the instruction file
	MarkerID   string      // marker a probe must expect; "" for missing files and symlinks
	Action     Action      // what the run did to the file
	BackupPath string      // backup holding the original bytes; "" unless injected
	Mode       os.FileMode // file mode preserved across restore
	Note       string      // why no marker exists (symlink); "" otherwise
}

// symlinkNote explains, in the report, why a symlinked instruction file got no
// verdict: the run deliberately never wrote through or over the link.
func symlinkNote(target string) string {
	return fmt.Sprintf("symlinked instruction file left untouched (-> %s); not verified", linkTarget(target))
}

// linkTarget renders a link target for display, tolerating an unreadable one.
func linkTarget(target string) string {
	if target == "" {
		return "?"
	}
	return target
}

// Session owns the mutating half of the round trip: it registers each backup
// before writing and keeps the records Restore needs to put every file back.
type Session struct {
	mu        sync.Mutex
	plan      *Plan
	backupDir string
	records   []Record
	restored  bool
}

// Records returns what the run did to each instruction file.
func (s *Session) Records() []Record {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Record, len(s.records))
	copy(out, s.records)
	return out
}

// Restore puts every injected file back to its original bytes and removes the
// backups. It is safe to call more than once. Files that were only skipped
// have nothing to restore. A backup that cannot be restored is reported in
// the returned error and kept on disk.
func (s *Session) Restore() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.restoreLocked()
}

// restoreLocked performs the restore while the caller holds s.mu. Holding the
// lock across the whole restore is what lets the signal handler exit without a
// concurrent inject writing another block after the originals came back.
func (s *Session) restoreLocked() error {
	if s.restored {
		return nil
	}
	s.restored = true

	var errs []error
	for _, rec := range s.records {
		if rec.BackupPath == "" {
			continue
		}
		orig, err := os.ReadFile(rec.BackupPath)
		if err != nil {
			errs = append(errs, fmt.Errorf("restore %s: read backup: %w", rec.Path, err))
			continue
		}
		if err := writeFileAtomic(rec.Path, orig, rec.Mode); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: %w", rec.Path, err))
			continue
		}
		if err := os.Remove(rec.BackupPath); err != nil {
			errs = append(errs, fmt.Errorf("restore %s: remove backup: %w", rec.Path, err))
		}
	}
	s.removeBackupDir()
	return errors.Join(errs...)
}

// RestoreOnSignal restores the session as soon as one of sigs arrives, then
// exits with the conventional 128+signal status. With no explicit signals it
// watches SIGINT, SIGTERM and SIGHUP, so both Ctrl-C and a closed terminal take
// the restore path. Arm it before Execute so the inject loop is covered.
func (s *Session) RestoreOnSignal(sigs ...os.Signal) {
	if len(sigs) == 0 {
		sigs = []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP}
	}
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, sigs...)
	go func() {
		sig := <-ch
		// Keep the session lock across restore and exit: a concurrent inject
		// loop is blocked on it and cannot write another block in between.
		s.mu.Lock()
		_ = s.restoreLocked()
		if ss, ok := sig.(syscall.Signal); ok {
			os.Exit(128 + int(ss))
		}
		os.Exit(1)
	}()
}

// removeBackupDir removes the backup directory and, when the default layout
// was used, its now-empty .harness-canary parent. Both are removed only when
// empty, so unrelated files are never touched.
func (s *Session) removeBackupDir() {
	if err := os.Remove(s.backupDir); err != nil {
		return // non-empty or already gone; nothing safe to do
	}
	if parent := filepath.Dir(s.backupDir); filepath.Base(parent) == ".harness-canary" {
		_ = os.Remove(parent)
	}
}

// injectFile backs up the entry's file, registers the backup on the session,
// then appends the canary block. The backup is written and recorded before the
// file is touched, so a crash or signal at any point leaves an intact original
// on disk for Restore. The session lock is held from the restored check
// through the write, so a signal handler either restores this file after its
// record exists or blocks the loop before it starts.
func (s *Session) injectFile(e Entry) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.restored {
		return errSessionRestored
	}

	orig, err := os.ReadFile(e.Path)
	if err != nil {
		return fmt.Errorf("read %s: %w", e.Path, err)
	}
	info, err := os.Stat(e.Path)
	if err != nil {
		return fmt.Errorf("stat %s: %w", e.Path, err)
	}
	mode := info.Mode().Perm()

	if err := os.MkdirAll(s.backupDir, 0o700); err != nil {
		return fmt.Errorf("create backup dir %s: %w", s.backupDir, err)
	}
	backupPath := filepath.Join(s.backupDir, flattenRel(e.Rel)+".bak")
	if err := os.WriteFile(backupPath, orig, 0o600); err != nil {
		return fmt.Errorf("back up %s: %w", e.Path, err)
	}

	// Register the backup before the first mutation, so Restore can always
	// replay an original for a file that was in flight when a signal landed.
	s.records = append(s.records, Record{
		Path:       e.Path,
		MarkerID:   e.Marker,
		Action:     ActionInjected,
		BackupPath: backupPath,
		Mode:       mode,
	})

	if err := writeFileAtomic(e.Path, appendCanaryBlock(orig, e.Block), mode); err != nil {
		// Best effort: put the original back right away. The backup is kept
		// either way, so Restore can still finish the job.
		_ = os.WriteFile(e.Path, orig, mode)
		return fmt.Errorf("inject into %s: %w", e.Path, err)
	}
	return nil
}

// renderBlock renders the delimited canary block for one marker.
func renderBlock(marker, rule string) string {
	return fmt.Sprintf(beginTagFmt+"\n%s\n"+endTagFmt+"\n", marker, rule, marker)
}

// appendCanaryBlock returns content with block appended on its own lines,
// separated from the original text by one blank line.
func appendCanaryBlock(content []byte, block string) []byte {
	out := make([]byte, 0, len(content)+len(block)+2)
	out = append(out, content...)
	switch {
	case len(out) == 0:
		// empty file: block starts at the top
	case out[len(out)-1] != '\n':
		out = append(out, '\n', '\n')
	default:
		out = append(out, '\n')
	}
	return append(out, block...)
}

// existingMarker reports the marker of the last canary block already present
// in the file, if any.
func existingMarker(path string) (string, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", false, err
	}
	matches := beginTagPattern.FindAllStringSubmatch(string(data), -1)
	if len(matches) == 0 {
		return "", false, nil
	}
	return matches[len(matches)-1][1], true, nil
}

// flattenRel turns a root-relative path into a single backup file name
// (".claude/CLAUDE.md" → ".claude__CLAUDE.md").
func flattenRel(rel string) string {
	return strings.ReplaceAll(filepath.ToSlash(rel), "/", "__")
}

// writeFileAtomic writes data to path via a temp file in the same directory
// followed by a rename, so readers never see a half-written file.
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".hcanary-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		os.Remove(name)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chmod(name, perm); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}
