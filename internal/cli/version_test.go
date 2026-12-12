package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// changelogVersionHeading matches a Keep-a-Changelog release heading
// ("## [0.2.0] - 2026-11-05").
var changelogVersionHeading = regexp.MustCompile(`(?m)^## \[([0-9]+\.[0-9]+\.[0-9]+)\]`)

// TestVersionMatchesRepoSurfaces pins the version-lockstep contract: Version is
// the authoritative source, and the VERSION file plus the newest CHANGELOG
// entry must agree with it. Bumping only one surface fails here on purpose.
func TestVersionMatchesRepoSurfaces(t *testing.T) {
	repoRoot := filepath.Join("..", "..")

	raw, err := os.ReadFile(filepath.Join(repoRoot, "VERSION"))
	if err != nil {
		t.Fatalf("read VERSION: %v", err)
	}
	if got := strings.TrimSpace(string(raw)); got != Version {
		t.Errorf("VERSION = %q but Version = %q: bump both together", got, Version)
	}

	changelog, err := os.ReadFile(filepath.Join(repoRoot, "CHANGELOG.md"))
	if err != nil {
		t.Fatalf("read CHANGELOG.md: %v", err)
	}
	m := changelogVersionHeading.FindStringSubmatch(string(changelog))
	if m == nil {
		t.Fatal(`CHANGELOG.md has no "## [x.y.z]" release heading`)
	}
	if m[1] != Version {
		t.Errorf("newest CHANGELOG entry = %q but Version = %q: bump both together", m[1], Version)
	}
}

// TestVersionFlagReportsVersion makes the compiled-in version reachable from the
// binary, so an installed build can be identified.
func TestVersionFlagReportsVersion(t *testing.T) {
	root := newRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetArgs([]string{"--version"})
	if err := root.Execute(); err != nil {
		t.Fatalf("--version: %v", err)
	}
	if !strings.Contains(out.String(), Version) {
		t.Errorf("--version output %q does not contain %q", out.String(), Version)
	}
	if want := "harness-canary version " + Version + "\n"; out.String() != want {
		t.Errorf("--version output = %q, want %q", out.String(), want)
	}
}
