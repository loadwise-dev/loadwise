package editorserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsonrpc"
)

// recordedConnection is a connection whose sent messages the test reads and answers.
type recordedConnection struct {
	*connection
	output bytes.Buffer
}

func newRecordedConnection() *recordedConnection {
	recorded := &recordedConnection{}
	recorded.connection = newConnection(&recorded.output)
	return recorded
}

func (r *recordedConnection) sent(t *testing.T) []map[string]any {
	t.Helper()
	var messages []map[string]any
	defer r.output.Reset()
	reader := jsonrpc.NewReader(bytes.NewReader(r.output.Bytes()))
	for {
		data, err := reader.Read()
		if err != nil {
			break
		}
		var made map[string]any
		if err := json.Unmarshal(data, &made); err != nil {
			t.Fatal(err)
		}
		messages = append(messages, made)
	}
	return messages
}

func (r *recordedConnection) answerTo(sent map[string]any, result string, failure string) {
	id := json.RawMessage(jsonNumber(int(sent["id"].(float64))))
	answer := message{ID: &id, Result: json.RawMessage(result)}
	if failure != "" {
		answer.Error = &responseError{internalError, failure}
	}
	r.resolve(answer)
}

func noticeServer() (*server, *recordedConnection) {
	s := newServer(Options{Output: &bytes.Buffer{}, PackageRoot: "none"})
	recorded := newRecordedConnection()
	s.connection = recorded.connection
	s.clientShowsOutput = true
	return s, recorded
}

func TestFolderStartsOnceWithLatestSettings(t *testing.T) {
	for _, staleFirst := range []bool{true, false} {
		server, connection := noticeServer()
		server.capabilities.configuration = true
		server.addFolder(workspaceFolder{URI: fileURI(t.TempDir()), Name: "shop"})
		folder := server.folders[0]
		t.Cleanup(func() { folder.session.dispose() })
		initial := connection.sent(t)[0]
		server.configurationChanged(nil)
		latest := connection.sent(t)[0]
		if staleFirst {
			connection.answerTo(initial, `[{"enabled":false}]`, "")
			if folder.session.revision != 0 {
				t.Error("initial reply started a scan while newer settings were pending")
			}
		}
		connection.answerTo(latest, `[{"severity":"hint"}]`, "")
		if folder.session.revision != 1 {
			t.Error("the latest reply must start the folder even when only severity changed")
		}
		if !staleFirst {
			connection.answerTo(initial, `[{"enabled":false}]`, "")
		}
		current := server.settingsFor(folder)
		if folder.session.revision != 1 || !current.enabled || current.severity != "hint" {
			t.Errorf("expected one scan with latest settings, got revision %d and %+v", folder.session.revision, current)
		}
	}
}

func TestRemovingFolderReleasesPendingConfigurationOnce(t *testing.T) {
	for _, lateReply := range []bool{false, true} {
		server, connection := noticeServer()
		removed := workspaceFolder{URI: fileURI(t.TempDir()), Name: "removed"}
		server.addFolder(workspaceFolder{URI: fileURI(t.TempDir()), Name: "shop"})
		server.addFolder(removed)
		remaining := server.folders[0]
		t.Cleanup(func() { remaining.session.dispose() })
		before := remaining.session.revision
		server.capabilities.configuration = true
		server.configurationChanged(nil)
		requests := connection.sent(t)
		server.removeFolder(removed)
		if lateReply {
			connection.answerTo(requests[1], `[{"enabled":false}]`, "")
		}
		connection.answerTo(requests[0], `[{"project":"shop.json"}]`, "")
		if remaining.session.revision != before+1 {
			t.Errorf("late reply %v: surviving folder did not restart once with its new project", lateReply)
		}
	}
}

func TestScanFailureNotices(t *testing.T) {
	folder := &folderState{root: t.TempDir(), name: "shop"}
	const generic = "Loadwise could not finish scanning shop. The Loadwise output shows why."
	gap := func(line string) string {
		return "Loadwise could not finish scanning shop completely: " + line + " The Loadwise output shows more."
	}
	informational := "Note: Checking 3 additional source file(s) outside the initial projects.\n" +
		"Note: dependency vulnerability checks need --online.\nNote: no frontend sources found.\n" +
		"Note: the project config in tsconfig.json does not set \"allowJs\".\n"
	for _, test := range []struct {
		name  string
		notes []string
		want  []string
	}{
		{"first line, once per folder", []string{"Skipped 2 files.\nsrc/a.ts\nsrc/b.ts", "Skipped 3 files."}, []string{gap("Skipped 2 files.")}},
		{"gap after a generic failure", []string{"", "Skipped 2 files.", ""}, []string{generic, gap("Skipped 2 files.")}},
		{"gap first silences the generic one", []string{"Skipped 2 files.", ""}, []string{gap("Skipped 2 files.")}},
		{"review totals", []string{"1 finding hidden by earlier review verdicts (loadwise agent verdicts list)\r\nSkipped 2 files."}, []string{gap("Skipped 2 files.")}},
		{"review totals alone", []string{"2 findings hidden by earlier review verdicts (loadwise agent verdicts list)"}, []string{gap("The checker reported incomplete coverage.")}},
		{"informational lines", []string{informational + "Skipped 2 files due to parse errors."}, []string{gap("Skipped 2 files due to parse errors.")}},
		{"only informational lines", []string{"Note: dependency vulnerability checks need --online.\nNote: no frontend sources found."},
			[]string{gap("Note: dependency vulnerability checks need --online.")}},
		{"skipped checker", []string{"Note: no tsconfig.json or jsconfig.json in " + strings.Repeat("workspace/", 20) + "; skipped the performance checker."},
			[]string{gap("No tsconfig.json or jsconfig.json found; skipped the performance checker.")}},
		{"shortened", []string{strings.Repeat("x", 400)}, []string{gap(strings.Repeat("x", 159) + "…")}},
	} {
		s, recorded := noticeServer()
		var got []string
		for _, note := range test.notes {
			s.notifyScanFailure(folder, note)
		}
		for _, sent := range recorded.sent(t) {
			got = append(got, member(sent, "params", "message").(string))
		}
		if !slices.Equal(got, test.want) {
			t.Errorf("%s: %q, want %q", test.name, got, test.want)
		}
	}
}

func TestRejectedScanWarningRetriesButRejectedOutputDoesNotRepeatIt(t *testing.T) {
	s, recorded := noticeServer()
	folder := &folderState{root: t.TempDir(), name: "shop"}
	s.notifyScanFailure(folder, "")
	s.notifyScanFailure(folder, "")
	first := recorded.sent(t)
	if len(first) != 1 {
		t.Fatalf("concurrent failures share one warning: %v", first)
	}
	recorded.answerTo(first[0], "", "Warning delivery failed")
	s.notifyScanFailure(folder, "")
	second := recorded.sent(t)
	if len(second) != 1 {
		t.Fatalf("an undelivered warning is retried: %v", second)
	}
	recorded.answerTo(second[0], `{"title":"Show Output"}`, "")
	if shown := recorded.sent(t); len(shown) != 1 || shown[0]["method"] != showOutputNotification {
		t.Fatalf("Show Output: %v", shown)
	}
	s.notifyScanFailure(folder, "")
	if again := recorded.sent(t); len(again) != 0 {
		t.Errorf("a delivered warning repeated: %v", again)
	}
}

func TestProjectWatches(t *testing.T) {
	recorded := newRecordedConnection()
	var errorsLogged []string
	caughtUp := 0
	watches := &projectWatches{connection: recorded.connection, logError: func(text string) { errorsLogged = append(errorsLogged, text) }}
	ids := func(messages []map[string]any, list string) []string {
		var found []string
		for _, sent := range messages {
			found = append(found, member(sent, "params", list).([]any)[0].(map[string]any)["id"].(string))
		}
		return found
	}
	only := func(what string) map[string]any {
		t.Helper()
		sent := recorded.sent(t)
		if len(sent) != 1 {
			t.Fatalf("%s: %v", what, sent)
		}
		return sent[0]
	}
	catchUp := func() { caughtUp++ }
	owner := "folder"

	watches.update(owner, "custom.json", "**/custom.json", catchUp)
	registered := only("registration")
	recorded.answerTo(registered, "null", "rejected once")
	retried := only("retry")
	id := ids([]map[string]any{registered}, "registrations")[0]
	if ids([]map[string]any{retried}, "registrations")[0] != id {
		t.Error("a retry keeps the registration id")
	}
	recorded.answerTo(retried, "null", "")
	if caughtUp != 1 {
		t.Errorf("caught up %d times", caughtUp)
	}
	watches.update(owner, "", nil, catchUp)
	release := only("release")
	recorded.answerTo(release, "null", "temporarily rejected")
	second := only("release retry")
	recorded.answerTo(second, "null", "temporarily rejected")
	watches.update(owner, "", nil, catchUp)
	third := only("release reconciled on the next update")
	if got := ids([]map[string]any{release, second, third}, "unregisterations"); !slices.Equal(got, []string{id, id, id}) {
		t.Errorf("releases: %v", got)
	}
	recorded.answerTo(third, "null", "")

	watches.update(owner, "other.json", "**/other.json", func() { t.Error("stale catch-up") })
	late := only("registration before shutdown")
	watches.stop()
	recorded.answerTo(late, "null", "")
	if got := ids([]map[string]any{only("late acknowledgement is released")}, "unregisterations"); got[0] != ids([]map[string]any{late}, "registrations")[0] {
		t.Errorf("late release: %v", got)
	}

	errorsLogged, caughtUp = nil, 0
	rejected := &projectWatches{connection: recorded.connection, logError: watches.logError}
	rejected.update(owner, "custom.json", "**/custom.json", catchUp)
	recorded.answerTo(only("first attempt"), "null", "registration rejected")
	recorded.answerTo(only("second attempt"), "null", "registration rejected")
	if extra := recorded.sent(t); len(extra) != 0 || caughtUp != 1 || len(errorsLogged) != 1 ||
		errorsLogged[0] != "Could not watch project custom.json: registration rejected" {
		t.Errorf("permanent rejection: %v %d %q", extra, caughtUp, errorsLogged)
	}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		filename := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(filename), 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(text), 0o666); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWorkspaceProbeDistinguishesMissingAndEmptyRoots(t *testing.T) {
	root := filepath.Join(t.TempDir(), "project")
	inputs, err := probeWorkspaceFiles(t.Context(), root, false)
	var pathError *os.PathError
	if inputs != nil || !errors.Is(err, os.ErrNotExist) || !errors.As(err, &pathError) || pathError.Path != root {
		t.Fatalf("expected the missing workspace error, got %+v %v", inputs, err)
	}
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	inputs, err = probeWorkspaceFiles(t.Context(), root, false)
	if err != nil || inputs == nil || inputs.hasFiles {
		t.Errorf("empty workspace: %+v %v", inputs, err)
	}
}

func TestSourceFolderNamedLikeBuildOutputIsAnInput(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"package.json": "{}"})
	for _, name := range []string{"build", "coverage", "dist", "target", "vendor"} {
		writeFiles(t, root, map[string]string{"src/" + name + "/view.tsx": ""})
		if classifyChange(root, filepath.Join(root, "src", name, "view.tsx"), "", false) != changeSource {
			t.Errorf("src/%s is source", name)
		}
		if classifyChange(root, filepath.Join(root, name, "view.tsx"), "", false) != changeIgnored {
			t.Errorf("%s at the root is output", name)
		}
	}
	probe, err := probeWorkspaceFiles(context.Background(), root, false)
	if err != nil || !probe.hasSource {
		t.Errorf("probe: %+v %v", probe, err)
	}
}

func globPattern(glob string) *regexp.Regexp {
	quoted := regexp.QuoteMeta(glob)
	for _, part := range [][2]string{{`\*\*/`, `(?:.*/)?`}, {`\*\*`, `.*`}, {`\*`, `[^/]*`}, {`\?`, `[^/]`}, {`\[`, `[`}, {`\]`, `]`}, {`\{`, `(?:`}, {`\}`, `)`}} {
		quoted = strings.ReplaceAll(quoted, part[0], part[1])
	}
	for strings.Contains(quoted, ",") {
		quoted = strings.Replace(quoted, ",", "|", 1)
	}
	return regexp.MustCompile("^" + quoted + "$")
}

func TestExtensionStartsForTheInputsTheServerScans(t *testing.T) {
	text, err := os.ReadFile(filepath.Join("..", "..", "..", "editor", "startup-inputs.js"))
	if err != nil {
		t.Fatal(err)
	}
	declared := func(name string) []string {
		match := regexp.MustCompile(name + ` =\s*'([^']*)'`).FindStringSubmatch(string(text))
		if match == nil {
			t.Fatalf("%s is not declared", name)
		}
		return strings.Fields(match[1])
	}
	started := declared("sourceSuffixes")
	for _, suffix := range sourceSuffixes {
		if !slices.Contains(started, suffix) {
			t.Errorf("the extension does not start for .%s", suffix)
		}
	}
	for _, suffix := range started {
		if suffix != "sql" && !slices.Contains(sourceSuffixes, suffix) && classifyChange(t.TempDir(), "x."+suffix, "", false) == changeIgnored {
			t.Errorf("the server ignores .%s", suffix)
		}
	}
	ignored := declared("ignoredFolders")
	slices.Sort(ignored)
	probed := slices.Sorted(slices.Values(ignoredFolders))
	if !slices.Equal(ignored, probed) {
		t.Errorf("ignored folders: %v, want %v", ignored, probed)
	}

	root := t.TempDir()
	for _, file := range strings.Fields("src/app.TS src/app.CPP service/APP.PY index.HTML.JINJA deploy/service.YAML .ENV.production " +
		"deploy/DOCKERFILE deploy/main.TF Jenkinsfile Jenkinsfile.release service.jenkinsfile vercel.json netlify.toml public/_headers " +
		"public/_redirects public/.htaccess nginx.prod.conf.template httpd.conf apache2.conf sites-enabled/api.conf " +
		"etc/nginx/projects/site.conf.template") {
		if !slices.ContainsFunc(watchedGlobs(), func(glob string) bool { return globPattern(glob).MatchString(file) }) {
			t.Errorf("%s is not watched", file)
		}
		for _, deleted := range []bool{false, true} {
			if classifyChange(root, filepath.Join(root, filepath.FromSlash(file)), "", deleted) != changeSource {
				t.Errorf("%s (deleted %v) does not rescan", file, deleted)
			}
		}
	}
}

func TestEditorResourceDefaultsAndTimeout(t *testing.T) {
	defaults := map[string]string{}
	editorResourceEnv(defaults, 1<<40)
	if threads := defaults["GOMAXPROCS"]; !slices.Contains([]string{"1", "2", "3", "4"}, threads) || defaults["GOGC"] != "100" || defaults["GOMEMLIMIT"] != "2048MiB" {
		t.Errorf("%v", defaults)
	}
	small := map[string]string{}
	editorResourceEnv(small, 1<<30)
	if small["GOMEMLIMIT"] != "512MiB" {
		t.Errorf("%v", small)
	}
	chosen := map[string]string{"GOMAXPROCS": "8", "GOGC": "400", "GOMEMLIMIT": "4GiB"}
	editorResourceEnv(chosen, 1<<40)
	if chosen["GOMAXPROCS"] != "8" || chosen["GOGC"] != "400" || chosen["GOMEMLIMIT"] != "4GiB" {
		t.Errorf("%v", chosen)
	}
	for value, want := range map[string]int{"0": 0, " 1234 ": 1234, "": 300_000, " ": 300_000, "invalid": 300_000, "5m": 300_000, "-1": 300_000, "00": 300_000, "1.5": 300_000} {
		if got := checkerTimeout(map[string]string{timeoutVariable: value}); got != want {
			t.Errorf("%q: %d, want %d", value, got, want)
		}
	}
	if checkerTimeout(map[string]string{}) != 300_000 {
		t.Error("default timeout")
	}
}

func helperProcess(t *testing.T, mode, timeout string) editorProcess {
	t.Helper()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	env := scanEnvironment(map[string]string{helperVariable: mode, timeoutVariable: timeout})
	return editorProcess{command: executable, cwd: t.TempDir(), env: env}
}

// A checker that hangs, or exits and leaves a descendant holding its pipes, is still held to the deadline and to
// cancellation; one that only needs its report drained succeeds.
func TestEditorDeadlineAndCancellationEndCheckers(t *testing.T) {
	for _, mode := range []string{"sleep", "leave-descendant"} {
		started := time.Now()
		_, err := runEditorProcess(context.Background(), helperProcess(t, mode, "1000"))
		if err == nil || !strings.Contains(err.Error(), "within 1000 ms ("+timeoutVariable+")") {
			t.Errorf("%s deadline: %v", mode, err)
		}
		cancelled, cancel := context.WithCancel(context.Background())
		time.AfterFunc(time.Second, cancel)
		_, err = runEditorProcess(cancelled, helperProcess(t, mode, "0"))
		if !errors.Is(err, context.Canceled) {
			t.Errorf("%s cancelled: %v", mode, err)
		}
		if time.Since(started) > 30*time.Second {
			t.Errorf("%s was not ended", mode)
		}
	}
	result, err := runEditorProcess(context.Background(), helperProcess(t, "report", "invalid"))
	if err != nil || result.code != 0 || result.stdout != `{"findings":[]}` {
		t.Errorf("report: %+v %v", result, err)
	}
}

func TestQueuedScanNeverStartsOnceCancelled(t *testing.T) {
	scanSlot <- struct{}{}
	cancelled, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		_, err := runEditorProcess(cancelled, editorProcess{command: "does-not-exist"})
		done <- err
	}()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Errorf("queued: %v", err)
	}
	<-scanSlot
	// With the slot free and the scan cancelled, either may be noticed first, so both orders are tried.
	for range 40 {
		if _, err := runEditorProcess(cancelled, editorProcess{command: "does-not-exist"}); !errors.Is(err, context.Canceled) {
			t.Fatalf("after the slot was free: %v", err)
		}
	}
	select {
	case scanSlot <- struct{}{}:
		<-scanSlot
	default:
		t.Error("a cancelled scan kept the slot")
	}
}

func selectionStampText(t *testing.T, root string) string {
	t.Helper()
	defer scanservice.EnableGit()()
	limit := selectionGitTimeoutMs
	defer func() { selectionGitTimeoutMs = limit }()
	selectionGitTimeoutMs = int(time.Minute / time.Millisecond)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	stamp, ok := polyglotSelectionStamp(ctx, root)
	if !ok {
		t.Fatal("no stamp")
	}
	return stamp.content
}

func TestPolyglotSelectionStampFollowsItsInputs(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"queue.py": "print(\"ready\")\n", "orders.ts": "export const orders = [];\n"})
	configured := filepath.Join(root, "global-ignore")
	for _, args := range [][]string{{"init", "--quiet"}, {"config", "core.excludesFile", configured}} {
		command := exec.Command("git", args...)
		command.Dir = root
		if output, err := command.CombinedOutput(); err != nil {
			t.Skipf("git: %v %s", err, output)
		}
	}
	seen := []string{selectionStampText(t, root)}
	writeFiles(t, root, map[string]string{"orders.ts": "// a TS-only edit\n"})
	if selectionStampText(t, root) != seen[0] {
		t.Error("a TypeScript edit changed the stamp")
	}
	changes := []map[string]string{
		{".git/info/exclude": "queue.py\n"},
		{"global-ignore": "queue.py\n"},
		{"loadwise.config.json": `{"ignore":["queue.py"]}`},
		{"queue.py": "print(\"later\")\n"},
		{"loadwise.config.jsonc": `{ "ignore": ["queue.py"] } // skip the queue`},
		{"loadwise.config.jsonc": `{ "ignore": [] }`},
	}
	for _, change := range changes {
		writeFiles(t, root, change)
		stamp := selectionStampText(t, root)
		if stamp == seen[len(seen)-1] {
			t.Errorf("%v left the stamp unchanged", change)
		}
		seen = append(seen, stamp)
	}
	large := t.TempDir()
	for index := range 9 {
		writeFiles(t, large, map[string]string{"queue-" + jsonNumber(index) + ".py": strings.Repeat("\x00", 1024*1024)})
	}
	if _, ok := polyglotSelectionStamp(context.Background(), large); ok {
		t.Error("the total bytes read are bounded")
	}
}
