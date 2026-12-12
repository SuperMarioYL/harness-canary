// Package cli wires the canary-recall protocol into a single command:
// `harness-canary run` detects instruction files, injects canary blocks,
// probes every installed harness headlessly, checks marker recall over each
// transcript store, restores the originals, and prints one red/green row per
// harness × instruction file.
package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/SuperMarioYL/harness-canary/internal/canary"
	"github.com/SuperMarioYL/harness-canary/internal/harness"
	"github.com/SuperMarioYL/harness-canary/internal/report"
)

// Execute runs the root command and terminates the process with the
// conventional exit status: 0 on an all-green (or not-verified-only) run,
// 1 when any row is red, 2 on usage or runtime errors.
func Execute() {
	root := newRootCmd()
	if err := root.Execute(); err != nil {
		os.Exit(2)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:     "harness-canary",
		Short:   "Prove which instruction files your coding agent actually loads",
		Version: Version,
		Long: `harness-canary verifies that coding-agent harnesses (Claude Code, Codex,
ZCode) actually load the instruction files you wrote for them.

One offline command injects a unique canary marker into every detected
instruction file, runs one trivial probe task per installed harness, and
checks each harness transcript for marker recall:

  green   the marker was recalled — the file was loaded
  red     the marker never appeared — the file was silently skipped
  yellow  no verdict — probe failed or the transcript store was unreadable

Originals are restored byte-for-byte after every run, including on Ctrl-C.`,
		SilenceUsage: true,
	}
	root.AddCommand(newRunCmd())
	return root
}

func newRunCmd() *cobra.Command {
	var (
		dryRun  bool
		asJSON  bool
		onlyOne string
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Inject canary instructions, probe the installed harnesses, report red/green per file",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.OutOrStdout(), runOptions{
				DryRun:  dryRun,
				JSON:    asJSON,
				Harness: onlyOne,
			})
		},
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false,
		"print the detect/inject plan without touching any files")
	cmd.Flags().BoolVar(&asJSON, "json", false,
		"write the verdict as JSON instead of a colored table")
	cmd.Flags().StringVar(&onlyOne, "harness", "",
		"verify only one harness ("+strings.Join(harness.Names(), ", ")+")")
	return cmd
}

type runOptions struct {
	DryRun  bool
	JSON    bool
	Harness string
}

// run is the whole happy path from plan §3: detect → plan → (dry-run |
// backup → inject → probe → recall → restore → report).
func run(out io.Writer, opts runOptions) error {
	root, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("resolve repo root: %w", err)
	}

	adapters := harness.All(root)
	if opts.Harness != "" {
		filtered, err := selectHarness(adapters, opts.Harness)
		if err != nil {
			return err
		}
		adapters = filtered
	}

	candidates := harness.Candidates(root, adapters)
	plan, err := canary.NewPlan(root, candidates, canary.Options{})
	if err != nil {
		return err
	}
	if opts.DryRun {
		return plan.WriteText(out)
	}

	// Create the session and arm crash-safe restore BEFORE the inject loop:
	// a Ctrl-C, SIGTERM or closed terminal during backup/inject must restore
	// the files already modified, not terminate with canary blocks on disk.
	// Arming only after plan.Execute used to leave that whole window exposed.
	session := plan.NewSession()
	session.RestoreOnSignal()
	if err := session.Execute(); err != nil {
		_ = session.Restore() // undo whatever was already injected
		return err
	}

	startedAt := time.Now()
	markers := sessionMarkers(session)
	rows := verifyAll(root, adapters, session, markers, startedAt)

	restoreErr := session.Restore()
	rep := report.Report{Root: root, Rows: rows}
	if opts.JSON {
		err = rep.WriteJSON(out)
	} else {
		err = rep.WriteText(out)
	}
	if err != nil {
		return err
	}
	if restoreErr != nil {
		fmt.Fprintf(os.Stderr, "harness-canary: warning: %v\n", restoreErr)
		return errors.New("some instruction files could not be restored from backup")
	}
	if rep.AnyRed() {
		os.Exit(1)
	}
	return nil
}

// verifyAll probes every adapter and assembles its verdict rows. A harness
// that cannot be probed (no CLI, probe failure, unreadable transcript store)
// contributes not-verified rows — never a false red.
func verifyAll(root string, adapters []harness.Adapter, session *canary.Session, markers []string, startedAt time.Time) []report.Row {
	var rows []report.Row
	for _, a := range adapters {
		inst := a.Detect()
		note := inst.Detail
		verified := false
		var recall harness.Recall

		if inst.Probeable() {
			fmt.Fprintf(os.Stderr, "harness-canary: probing %s...\n", a.Title())
			if _, probeErr := a.RunProbe(harness.ProbeTask{
				Prompt: harness.DefaultProbePrompt,
				Expect: markers,
			}); probeErr != nil {
				note = clipNote("probe failed: " + probeErr.Error())
			} else {
				rec, err := a.ParseTranscript(markers, startedAt)
				switch {
				case err != nil:
					note = clipNote("transcript scan failed: " + err.Error())
				case !rec.Complete:
					note = clipNote("transcript store incomplete: " + strings.Join(rec.Notes, "; "))
				default:
					verified = true
					note = ""
					recall = rec
				}
			}
		}

		rows = append(rows, harness.Evaluate(root, a.Title(), verified, note, session.Records(), recall)...)
	}
	return rows
}

// selectHarness filters the adapter list by the --harness id.
func selectHarness(adapters []harness.Adapter, name string) ([]harness.Adapter, error) {
	for _, a := range adapters {
		if a.Name() == name {
			return []harness.Adapter{a}, nil
		}
	}
	return nil, fmt.Errorf("unknown harness %q (known: %s)", name, strings.Join(harness.Names(), ", "))
}

// sessionMarkers collects the marker of every injected (or already-present)
// canary block; these are exactly the strings a probe transcript must recall.
func sessionMarkers(session *canary.Session) []string {
	var markers []string
	for _, rec := range session.Records() {
		if rec.MarkerID != "" {
			markers = append(markers, rec.MarkerID)
		}
	}
	return markers
}

// clipNote bounds a note so a probe's captured output tail cannot flood the
// report; the full text still lands in the table's truncated evidence cell.
func clipNote(s string) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) > 240 {
		return string(runes[:240]) + "…"
	}
	return string(runes)
}
