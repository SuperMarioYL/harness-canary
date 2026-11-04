// Package report renders the run verdict: a red/green table with one row per
// harness × instruction file for the terminal, and the same report as JSON
// for scripting. It is presentation only — rows are assembled by the harness
// package; colors degrade to plain text automatically on non-TTY output or
// when NO_COLOR is set (fatih/color default).
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/fatih/color"
)

// Status is the verdict for one harness × instruction file.
type Status string

const (
	// StatusLoaded means the canary marker was recalled in the harness
	// transcript: the instruction file was loaded.
	StatusLoaded Status = "loaded"
	// StatusNotLoaded means the marker never appeared: the file was
	// silently skipped.
	StatusNotLoaded Status = "not-loaded"
	// StatusNotVerified means no verdict is possible — the harness has no
	// CLI on PATH (desktop install), the probe failed, or the transcript
	// store was unreadable. Never a false red.
	StatusNotVerified Status = "not-verified"
)

// Row is one verdict line in the report.
type Row struct {
	Harness  string `json:"harness"`
	File     string `json:"file"`
	Status   Status `json:"status"`
	Evidence string `json:"evidence,omitempty"` // transcript reference proving the marker recall
	Note     string `json:"note,omitempty"`     // why a row is not verified
}

// Report is the full run verdict. AnyRed drives the exit code (1 on any red).
type Report struct {
	Root string `json:"root"`
	Rows []Row  `json:"rows"`
}

// AnyRed reports whether any row is a red (not loaded).
func (r Report) AnyRed() bool {
	for _, row := range r.Rows {
		if row.Status == StatusNotLoaded {
			return true
		}
	}
	return false
}

// WriteJSON writes the report as indented JSON with a trailing newline. Rows is
// always an array: a run that assembled no verdicts emits an empty list, so a
// consumer can iterate the field unconditionally.
func (r Report) WriteJSON(w io.Writer) error {
	if r.Rows == nil {
		r.Rows = []Row{}
	}
	enc, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return err
	}
	_, err = w.Write(append(enc, '\n'))
	return err
}

// maxEvidenceWidth bounds the evidence/note column; longer references are
// middle-truncated so the table stays readable.
const maxEvidenceWidth = 72

// WriteText writes the colored verdict table. Cell text is laid out from
// uncolored strings, then colored, so column alignment holds with colors on
// or off.
func (r Report) WriteText(w io.Writer) error {
	var b strings.Builder
	fmt.Fprintf(&b, "harness-canary report\nroot: %s\n", r.Root)
	if len(r.Rows) == 0 {
		fmt.Fprintln(&b, "no instruction files with canary markers to verify")
		_, err := io.WriteString(w, b.String())
		return err
	}

	wHarness, wFile, wVerdict := len("harness"), len("file"), len("verdict")
	for _, row := range r.Rows {
		if l := len(row.Harness); l > wHarness {
			wHarness = l
		}
		if l := len(row.File); l > wFile {
			wFile = l
		}
		if l := len(statusLabel(row.Status)); l > wVerdict {
			wVerdict = l
		}
	}
	wEvidence := 0
	for _, row := range r.Rows {
		if l := len(evidenceCell(row)); l > wEvidence {
			wEvidence = l
		}
	}
	if wEvidence > maxEvidenceWidth {
		wEvidence = maxEvidenceWidth
	}

	header := color.New(color.Bold).Sprintf("%-*s  %-*s  %-*s  %s",
		wHarness, "harness", wFile, "file", wVerdict, "verdict", "evidence")
	fmt.Fprintln(&b, header)
	for _, row := range r.Rows {
		fmt.Fprintf(&b, "%-*s  %-*s  %s  %s\n",
			wHarness, row.Harness,
			wFile, row.File,
			colorStatus(row.Status),
			truncateMiddle(evidenceCell(row), wEvidence))
	}

	var loaded, notLoaded, notVerified int
	for _, row := range r.Rows {
		switch row.Status {
		case StatusLoaded:
			loaded++
		case StatusNotLoaded:
			notLoaded++
		case StatusNotVerified:
			notVerified++
		}
	}
	var counts []string
	if loaded > 0 {
		counts = append(counts, fmt.Sprintf("%d loaded", loaded))
	}
	if notLoaded > 0 {
		counts = append(counts, fmt.Sprintf("%d not loaded", notLoaded))
	}
	if notVerified > 0 {
		counts = append(counts, fmt.Sprintf("%d not verified", notVerified))
	}
	fmt.Fprintf(&b, "\n%s\n", strings.Join(counts, ", "))
	_, err := io.WriteString(w, b.String())
	return err
}

// statusLabel is the plain verdict word (used for column widths and color).
func statusLabel(s Status) string {
	switch s {
	case StatusLoaded:
		return "LOADED"
	case StatusNotLoaded:
		return "NOT LOADED"
	case StatusNotVerified:
		return "NOT VERIFIED"
	default:
		return string(s)
	}
}

func colorStatus(s Status) string {
	switch s {
	case StatusLoaded:
		return color.New(color.FgGreen, color.Bold).Sprint(statusLabel(s))
	case StatusNotLoaded:
		return color.New(color.FgRed, color.Bold).Sprint(statusLabel(s))
	default:
		return color.New(color.FgYellow, color.Bold).Sprint(statusLabel(s))
	}
}

// evidenceCell picks the cell text: the transcript reference when the marker
// was recalled, otherwise the note explaining a not-verified row, otherwise
// an em dash for a plain red.
func evidenceCell(row Row) string {
	switch {
	case row.Evidence != "":
		return row.Evidence
	case row.Note != "":
		return row.Note
	default:
		return "—"
	}
}

// truncateMiddle shortens s to at most max runes, keeping both ends and
// joining with an ellipsis, so path-like references stay recognizable.
func truncateMiddle(s string, max int) string {
	runes := []rune(s)
	if max <= 0 || len(runes) <= max {
		return s
	}
	if max == 1 {
		return "…"
	}
	head := (max - 1) / 2
	tail := max - 1 - head
	return string(runes[:head]) + "…" + string(runes[len(runes)-tail:])
}
