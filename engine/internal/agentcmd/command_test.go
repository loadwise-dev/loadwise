package agentcmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// project is a throwaway project with its own history home, made the current folder.
func project(t *testing.T) (root, state string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, state = filepath.Join(base, "project"), filepath.Join(base, "state")
	writeFile(t, filepath.Join(root, "package.json"), "{}")
	writeFile(t, filepath.Join(state, "marker"), "")
	for _, name := range []string{"LOCALAPPDATA", "XDG_STATE_HOME"} {
		t.Setenv(name, state)
	}
	for _, name := range []string{"HOME", "USERPROFILE"} {
		t.Setenv(name, filepath.Join(base, "home"))
	}
	t.Setenv("LOADWISE_AGENT", "0")
	t.Chdir(root)
	return root, state
}

func writeFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func storeFolder(state, root, suffix string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(state, "loadwise", "review-history", hex.EncodeToString(sum[:])+suffix)
}

func record(sequence, suffix string) string {
	return "1700000000000-" + strings.Repeat("0", 19) + sequence + "-00000000-0000-4000-8000-000000000000" + suffix
}

func answer(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	code := Run(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func TestUsageAndErrors(t *testing.T) {
	project(t)
	for _, test := range []struct {
		name           string
		args           []string
		code           int
		stdout, stderr string
	}{
		{"help", []string{"--help"}, 0, "Usage: loadwise agent <command>", ""},
		{"not ported", []string{"nope"}, 2, "", "Usage: loadwise agent <command>"},
		{"instructions", []string{"instructions"}, 0, "- For a terminal handoff", ""},
		{"instructions extra", []string{"instructions", "x"}, 2, "", "Usage: loadwise agent instructions\n"},
		{"prompt", []string{"prompt", "--pr"}, 0, "--only perf,rel --changed-since origin/main --json", ""},
		{"prompt bad checkers", []string{"prompt", "--checkers", "a b"}, 2, "", "Usage: loadwise agent prompt"},
		{"prompt unsafe ref", []string{"prompt", "--changed-since", "a;b"}, 2, "", "Usage: loadwise agent prompt"},
		{"pending argument", []string{"pending", "x"}, 2, "", "Unexpected Loadwise error."},
		{"pending option", []string{"pending", "--x"}, 2, "", "Unknown option '--x'\n"},
		{"history checker", []string{"history", "nope"}, 2, "", "Unknown checker in agent history: nope\n"},
		{"history option", []string{"history", "--x"}, 2, "", "Unknown option in agent history: --x\n"},
		{"forget empty selector", []string{"forget", "--rule", " "}, 2, "", "Selectors for forgetting verdicts cannot be empty.\n"},
	} {
		code, stdout, stderr := answer(t, test.args...)
		if code != test.code || !strings.Contains(stdout, test.stdout) || !strings.Contains(stderr, test.stderr) {
			t.Errorf("%s: code %d, stdout %.80q, stderr %q", test.name, code, stdout, stderr)
		}
	}
}

func TestHistoryAndForget(t *testing.T) {
	root, state := project(t)
	store := storeFolder(state, root, "")
	writeFile(t, filepath.Join(store, record("1", ".json")),
		`{"applied":[{"id":"a","checker":"perf"},{"id":"b","checker":"rel"}],"reversal":{},"reversalState":"applying"}`)
	review := filepath.Join(store, record("2", ".review.json"))
	writeFile(t, review, `{"at":"x","outcomes":[{"id":"a","checker":"perf","ruleId":"r","status":"false-positive","rootFile":"src/a.ts"},`+
		`{"id":"b","checker":"rel","status":"fixed"}]}`)

	_, stdout, stderr := answer(t, "history", "performance")
	want := `{"enabled":true,"runs":[{"applied":[],"reversalState":"applying","reversalId":"` +
		strings.TrimSuffix(record("1", ".json"), ".json") +
		`","planned":[{"id":"a","checker":"perf"}],"manual":[],"pendingReview":[],"alreadyApplied":[],"failed":[]}],` +
		`"reviews":[{"id":"a","checker":"perf","ruleId":"r","status":"false-positive","rootFile":"src/a.ts"}]}` + "\n"
	if stdout != want {
		t.Fatalf("history: %s %s", stdout, stderr)
	}

	for _, test := range []struct {
		args []string
		want string
	}{
		{[]string{"forget", "--file", "src/b.ts"}, `{"forgotten":0}`},
		{[]string{"forget", "--rule", "r", "--file", "src/a.ts"}, `{"forgotten":1}`},
		{[]string{"forget"}, `{"forgotten":0}`},
	} {
		if _, stdout, stderr := answer(t, test.args...); stdout != test.want+"\n" {
			t.Fatalf("%v: %s %s", test.args, stdout, stderr)
		}
	}
	kept, err := os.ReadFile(review)
	if err != nil || string(kept) != `{"at":"x","outcomes":[{"id":"b","checker":"rel","status":"fixed"}]}` {
		t.Fatalf("rewritten record: %s %v", kept, err)
	}
}

func TestDamagedAndLinkedHistoryIsRefused(t *testing.T) {
	root, state := project(t)
	store := storeFolder(state, root, "")
	file := filepath.Join(store, record("1", ".json"))
	writeFile(t, file, "[]")
	if code, _, stderr := answer(t, "history"); code != 2 || stderr != "Invalid Loadwise history file: "+file+"\n" {
		t.Fatalf("damaged: %d %q", code, stderr)
	}
	writeFile(t, file, "{}")
	if err := os.Link(file, filepath.Join(state, "second")); err != nil {
		t.Skip("no hard links here:", err)
	}
	if code, _, _ := answer(t, "history"); code != 2 {
		t.Fatal("a record with a second name was read")
	}
}

func TestPendingListsOnlyThisProjectsReports(t *testing.T) {
	root, state := project(t)
	inbox := storeFolder(state, root, ".pending")
	save := func(name, directory string, version int) {
		event, err := json.Marshal(map[string]any{
			"version": version, "command": "check", "directory": directory, "report": map[string]any{},
		})
		if err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(inbox, name, "report.json"), string(event))
	}
	save("run-1700000000001-aaaaaa", root, 1)
	save("run-1700000000000-bbbbbb", root, 1)
	save("run-1700000000002-cccccc", root, 2)
	save("run-1700000000003-dddddd", filepath.Join(root, "gone"), 1)
	save("run-1700000000004-eeeeee", "relative", 1)
	save("run-1700000000005-ffffff", filepath.Dir(root), 1)
	writeFile(t, filepath.Join(inbox, "run-1700000000006-gggggg", "report.json"), "{")

	files, err := pendingReviews(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, file := range files {
		names = append(names, filepath.Base(filepath.Dir(file)))
	}
	if got := strings.Join(names, " "); got != "run-1700000000000-bbbbbb run-1700000000001-aaaaaa" {
		t.Fatal(got)
	}
}
