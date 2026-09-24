package cli

import (
	"errors"
	"os"
	"path/filepath"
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
