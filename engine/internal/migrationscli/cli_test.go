package migrationscli

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, root, rel, content string) string {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return full
}

func TestHelp(t *testing.T) {
	res := Run(Options{Cwd: t.TempDir(), Args: []string{"--help"}})
	if res.Code != 0 {
		t.Fatalf("expected exit 0, got %d (stderr=%q)", res.Code, res.Stderr)
	}
	if !strings.Contains(res.Stdout, "loadwise rel migrations") {
		t.Fatalf("unexpected help output: %q", res.Stdout)
	}
}

func TestInvalidOptions(t *testing.T) {
	dir := t.TempDir()
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--dialect", "oracle"}, "--dialect must be postgres, mysql, sqlite, or sqlserver."},
		{[]string{"--min-impact", "huge"}, "--min-impact must be one of low, medium, high, critical."},
		{[]string{"--ignore", "migration-nope"}, "Unknown migration rule: migration-nope"},
		{[]string{"--write-baseline", "--changed-since", "main"}, "--write-baseline records every migration; it cannot be combined with --changed-since."},
	}
	for _, tc := range cases {
		res := Run(Options{Cwd: dir, Args: tc.args})
		if res.Code != 2 {
			t.Fatalf("args %v: expected exit 2, got %d (stderr=%q)", tc.args, res.Code, res.Stderr)
		}
		if strings.TrimSpace(res.Stderr) != tc.want {
			t.Fatalf("args %v: stderr=%q, want %q", tc.args, res.Stderr, tc.want)
		}
	}
}

// The command answers parseArgs errors itself, in Node's words; it has no other CLI to hand over to.
func TestParseArgsErrors(t *testing.T) {
	cases := []struct {
		args []string
		want string
	}{
		{[]string{"--unknown-flag"}, "Unknown option --unknown-flag. Run loadwise rel migrations --help"},
		{[]string{"-hx"}, "Unknown option -x. Run loadwise rel migrations --help"},
		{[]string{"--json=1"}, "Option '--json' does not take an argument\n"},
		{[]string{"--baseline"}, "Option '--baseline <value>' argument missing\n"},
		{[]string{"--write-baseline", "--baseline", "--json"}, "Option '--baseline' argument is ambiguous.\n"},
		{[]string{"--changed-since", "-x"}, "Option '--changed-since' argument is ambiguous.\n"},
		{[]string{"--concurrency=fast"}, "--concurrency must be off, auto or a positive whole number (got fast).\n"},
	}
	dir := t.TempDir()
	for _, tc := range cases {
		res := Run(Options{Cwd: dir, Args: tc.args})
		if res.Code != 2 || res.Stdout != "" || !strings.HasPrefix(res.Stderr, tc.want) {
			t.Errorf("args %v: %+v, want stderr starting %q", tc.args, res, tc.want)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("a file was written: %v %v", entries, err)
	}
}

func TestUnwritableBaselineReportsNodeError(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing", "baseline.json")
	res := Run(Options{Cwd: dir, Args: []string{"--write-baseline", "--baseline=missing/baseline.json"}})
	want := "ENOENT: no such file or directory, open '" + missing + "'\n"
	if res.Code != 2 || !strings.HasSuffix(res.Stderr, want) {
		t.Errorf("%+v, want %q", res, want)
	}
}

func TestChangedSinceReadsGit(t *testing.T) {
	dir := t.TempDir()
	git := func(args ...string) {
		command := exec.Command("git", append([]string{"-c", "user.name=Test", "-c", "user.email=test@example.invalid"}, args...)...)
		command.Dir = dir
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, output)
		}
	}
	writeFile(t, dir, "m.sql", "CREATE INDEX a ON t (a);\n")
	git("init", "-q")
	git("add", ".")
	git("commit", "-qm", "base")
	res := Run(Options{Cwd: dir, Args: []string{"m.sql", "--dialect", "postgres", "--changed-since", "HEAD"}})
	if res.Code != 0 || !strings.Contains(res.Stdout, "1 migration file(s) checked, 0 finding(s).") {
		t.Errorf("%+v, want an unchanged migration to pass", res)
	}
}

func TestPostgresBaselineRoundTrip(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "prisma/migrations/migration_lock.toml", "provider = \"postgresql\"\n")
	writeFile(t, dir, "prisma/migrations/20260101_init/migration.sql", "CREATE INDEX idx_users_email ON users (email);\n")

	// Without baseline: enforced, exits 1, prints hint to stderr.
	res := Run(Options{Cwd: dir, Args: []string{"--json"}})
	if res.Code != 1 {
		t.Fatalf("expected exit 1, got %d (stderr=%q stdout=%q)", res.Code, res.Stderr, res.Stdout)
	}
	if !strings.Contains(res.Stderr, "All 1 migration file(s) are enforced.") {
		t.Fatalf("missing baseline hint in stderr: %q", res.Stderr)
	}
	var parsed struct {
		ScannedFiles int `json:"scannedFiles"`
		Findings     []struct {
			RuleID      string `json:"ruleId"`
			ID          string `json:"id"`
			ImpactLevel string `json:"impactLevel"`
		} `json:"findings"`
	}
	if err := json.Unmarshal([]byte(res.Stdout), &parsed); err != nil {
		t.Fatalf("invalid json: %v\n%s", err, res.Stdout)
	}
	if parsed.ScannedFiles != 1 || len(parsed.Findings) == 0 {
		t.Fatalf("unexpected result: %+v", parsed)
	}
	if parsed.Findings[0].ID == "" || parsed.Findings[0].ImpactLevel == "" {
		t.Fatalf("expected id and impactLevel on finding: %+v", parsed.Findings[0])
	}

	// Write baseline.
	w := Run(Options{Cwd: dir, Args: []string{"--write-baseline"}})
	if w.Code != 0 {
		t.Fatalf("--write-baseline failed: %d %q", w.Code, w.Stderr)
	}
	if !strings.Contains(w.Stdout, "Wrote 1 migration file(s) to loadwise.migrations-baseline.json.") {
		t.Fatalf("unexpected write-baseline output: %q", w.Stdout)
	}

	// With baseline: exits 0, hidden contextual finding.
	after := Run(Options{Cwd: dir, Args: nil})
	if after.Code != 0 {
		t.Fatalf("expected exit 0 after baseline, got %d (stderr=%q stdout=%q)", after.Code, after.Stderr, after.Stdout)
	}
	if !strings.Contains(after.Stdout, "lower-confidence finding(s) hidden") {
		t.Fatalf("expected hidden contextual line: %q", after.Stdout)
	}

	// With --all-findings: still exits 0, shows Needs review section.
	all := Run(Options{Cwd: dir, Args: []string{"--all-findings"}})
	if all.Code != 0 {
		t.Fatalf("expected exit 0 with --all-findings, got %d", all.Code)
	}
	if !strings.Contains(all.Stdout, "Needs review (lower confidence):") {
		t.Fatalf("expected Needs review heading: %q", all.Stdout)
	}
}

// Git reports real paths, so a migration reached through a junction must compare as its real path: otherwise
// --changed-since treats a changed file as unchanged. Windows creates this junction in every profile.
func TestCanonicalPathFollowsJunctions(t *testing.T) {
	localAppData := os.Getenv("LOCALAPPDATA")
	junction := filepath.Join(localAppData, "Application Data")
	if info, err := os.Lstat(junction); localAppData == "" || err != nil || info.Mode()&os.ModeIrregular == 0 {
		t.Skip("no junction to follow")
	}
	if got, want := canonicalPath(junction), canonicalPath(localAppData); got != want {
		t.Errorf("canonicalPath(%q) = %q, want %q", junction, got, want)
	}
}

func TestSkippedProviderIsPrintedWithoutControlCharacters(t *testing.T) {
	dir := t.TempDir()
	writeFile(t, dir, "prisma/migrations/migration_lock.toml", "provider = \"mongo\x1b[2Jdb\"\n")
	writeFile(t, dir, "prisma/migrations/001/migration.sql", "SELECT 1;\n")
	res := Run(Options{Cwd: dir, Args: []string{"--json"}})
	if !strings.Contains(res.Stderr, "mongo\ufffd[2Jdb") || strings.Contains(res.Stderr, "\x1b") {
		t.Errorf("stderr = %q", res.Stderr)
	}
}

func TestRealpathFollowsJunctions(t *testing.T) {
	localAppData := os.Getenv("LOCALAPPDATA")
	junction := filepath.Join(localAppData, "Application Data")
	if info, err := os.Lstat(junction); localAppData == "" || err != nil || info.Mode()&os.ModeIrregular == 0 {
		t.Skip("no junction to follow")
	}
	got, gotOK := realpathNative(junction)
	want, wantOK := realpathNative(localAppData)
	if !gotOK || !wantOK || got != want {
		t.Errorf("realpathNative(%q) = %q, want %q", junction, got, want)
	}
}
