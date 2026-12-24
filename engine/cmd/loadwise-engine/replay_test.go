package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The tests of result replay run `loadwise-engine check` as users do: one process per check. The test binary is the
// engine: started with engineRoleVariable set, it runs main instead of the tests.
const engineRoleVariable = "LOADWISE_TEST_AS_ENGINE"

func TestMain(m *testing.M) {
	if os.Getenv(engineRoleVariable) == "1" {
		main()
		return
	}
	os.Exit(m.Run())
}

const (
	replayDebugPrefix = "loadwise-engine: replay: "
	// engineDebugPrefix starts every line the engine prints about itself, which it does only when asked to.
	engineDebugPrefix = "loadwise-engine: "
	// storeTries bounds the waiting for a result to be stored: it is refused while a file it read is too new for
	// its time stamp to be trusted, and while another program changes a folder above the project.
	storeTries = 60
	storePause = 60 * time.Millisecond
)

// replayFixture is a project in a temporary folder with everything a check reads outside it: the Loadwise package,
// the cache and state folders and the global Git settings.
type replayFixture struct {
	t *testing.T
	// base holds everything; home is the folder above the project.
	base, home, project string
	engine              string
	environment         []string
	checks              int
}

// checkResult is what one check printed, without the lines only LOADWISE_CHECK_DEBUG adds: they hold timings.
type checkResult struct {
	stdout, stderr string
	code           int
	// replayed: the result came from the store.
	replayed bool
	// notes say why a check was not replayed or its result not stored.
	notes []string
}

func (result checkResult) output() string {
	return fmt.Sprintf("exit %d\n--- stdout\n%s--- stderr\n%s", result.code, result.stdout, result.stderr)
}

func (result checkResult) stored() bool {
	return !result.replayed && !slices.ContainsFunc(result.notes, func(note string) bool {
		return strings.Contains(note, "not stored") || strings.Contains(note, "cannot hold")
	})
}

// repositoryRoot is the Loadwise package this engine belongs to.
func repositoryRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// astGrepBinary finds the ast-grep binary of this platform in the node_modules of the repository or of a folder
// above it, "" when it is not installed.
func astGrepBinary(t *testing.T) string {
	t.Helper()
	architecture := map[string]string{"amd64": "x64", "arm64": "arm64"}[runtime.GOARCH]
	name, binary := "", "ast-grep"
	switch runtime.GOOS {
	case "windows":
		name, binary = "cli-win32-"+architecture+"-msvc", "ast-grep.exe"
	case "darwin":
		name = "cli-darwin-" + architecture
	case "linux":
		name = "cli-linux-" + architecture + "-gnu"
	}
	for directory := repositoryRoot(t); name != "" && architecture != ""; directory = filepath.Dir(directory) {
		candidate := filepath.Join(directory, "node_modules", "@ast-grep", name, binary)
		if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
			return candidate
		}
		if filepath.Dir(directory) == directory {
			break
		}
	}
	return ""
}

// installAstGrep gives the fixture its own copy of ast-grep, so that the project's other languages are checked and
// nothing the check reads lies outside the fixture. It reports whether ast-grep is installed here at all.
func (fixture *replayFixture) installAstGrep() bool {
	fixture.t.Helper()
	binary := astGrepBinary(fixture.t)
	if binary == "" {
		return false
	}
	content, err := os.ReadFile(binary)
	if err != nil {
		fixture.t.Fatal(err)
	}
	directory := filepath.Join(fixture.base, "ast-grep")
	if err := os.MkdirAll(directory, 0o755); err != nil {
		fixture.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, filepath.Base(binary)), content, 0o755); err != nil {
		fixture.t.Fatal(err)
	}
	fixture.environment = append(fixture.environment, "LOADWISE_AST_GREP_DIR="+directory)
	return true
}

func newReplayFixture(t *testing.T) *replayFixture {
	t.Helper()
	if testing.Short() {
		t.Skip("runs the engine many times")
	}
	engine, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	base := t.TempDir()
	fixture := &replayFixture{t: t, base: base, home: filepath.Join(base, "home"), project: filepath.Join(base, "home", "project"), engine: engine}
	packageRoot := filepath.Join(base, "package")
	if err := os.CopyFS(filepath.Join(packageRoot, "polyglot"), os.DirFS(filepath.Join(repositoryRoot(t), "polyglot"))); err != nil {
		t.Fatal(err)
	}
	local := filepath.Join(base, "local")
	fixture.write(filepath.Join(local, "loadwise", "review-history", "readme.txt"), "")
	// Verdict history counts only in folders that are the user's alone, so a check lists it only then.
	for _, folder := range []string{filepath.Join(local, "loadwise"), filepath.Join(local, "loadwise", "review-history")} {
		if err := os.Chmod(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	fixture.write(filepath.Join(base, "timings", "readme.txt"), "")
	fixture.write(filepath.Join(base, "gitignore-global"), "*.swp\n")
	fixture.write(filepath.Join(base, "gitconfig"), "[user]\n\tname = Test\n\temail = test@example.invalid\n[core]\n\tautocrlf = false\n\texcludesFile = "+
		filepath.ToSlash(filepath.Join(base, "gitignore-global"))+"\n[init]\n\tdefaultBranch = main\n")
	dropped := []string{"CI=", "LOADWISE_", "GIT_", "NO_COLOR=", "FORCE_COLOR=", "XDG_STATE_HOME=", "LOCALAPPDATA="}
	for _, variable := range os.Environ() {
		upper := strings.ToUpper(variable)
		if !slices.ContainsFunc(dropped, func(prefix string) bool { return strings.HasPrefix(upper, prefix) }) {
			fixture.environment = append(fixture.environment, variable)
		}
	}
	fixture.environment = append(fixture.environment,
		engineRoleVariable+"=1",
		"LOADWISE_REPLAY=1",
		"LOADWISE_CHECK_DEBUG=1",
		"LOADWISE_PACKAGE_ROOT="+packageRoot,
		"LOADWISE_SCAN_CACHE_ROOT="+filepath.Join(local, "loadwise-cache"),
		"LOCALAPPDATA="+local,
		"XDG_STATE_HOME="+local,
		"GIT_CONFIG_GLOBAL="+filepath.Join(base, "gitconfig"),
		"GIT_CONFIG_NOSYSTEM=1",
	)
	fixture.write("package.json", `{"name":"fixture","version":"1.0.0","private":true}`+"\n")
	fixture.write("src/app.js", "function send(to, from, subject, body, cc, bcc, replyTo) {\n  return [to, from, subject, body, cc, bcc, replyTo].join(\",\");\n}\n\nmodule.exports = { send };\n")
	fixture.write("src/util.js", "function add(left, right) {\n  const unused = left * 2;\n  return left + right;\n}\n\nmodule.exports = { add };\n")
	fixture.write("src/notes.local", "ignored by Git\n")
	fixture.write(".gitignore", "node_modules\n*.local\n")
	return fixture
}

func (fixture *replayFixture) path(name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(fixture.project, filepath.FromSlash(name))
}

func (fixture *replayFixture) write(name string, content string) string {
	fixture.t.Helper()
	path := fixture.path(name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		fixture.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		fixture.t.Fatal(err)
	}
	return path
}

func (fixture *replayFixture) read(name string) string {
	fixture.t.Helper()
	content, err := os.ReadFile(fixture.path(name))
	if err != nil {
		fixture.t.Fatal(err)
	}
	return string(content)
}

func (fixture *replayFixture) remove(name string) {
	fixture.t.Helper()
	if err := os.RemoveAll(fixture.path(name)); err != nil {
		fixture.t.Fatal(err)
	}
}

func (fixture *replayFixture) rename(from string, to string) {
	fixture.t.Helper()
	if err := os.Rename(fixture.path(from), fixture.path(to)); err != nil {
		fixture.t.Fatal(err)
	}
}

// git runs a Git command in the project with the fixture's settings.
func (fixture *replayFixture) git(args ...string) string {
	fixture.t.Helper()
	command := exec.Command("git", args...)
	command.Dir = fixture.project
	command.Env = fixture.environment
	output, err := command.CombinedOutput()
	if err != nil {
		fixture.t.Fatalf("git %v: %v\n%s", args, err, output)
	}
	return string(output)
}

// commit makes the project a repository with everything committed.
func (fixture *replayFixture) commit() {
	fixture.t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		fixture.t.Skip("git is not installed")
	}
	fixture.git("init", "-q")
	fixture.git("add", ".")
	fixture.git("commit", "-q", "-m", "base")
}

// run starts one check in a folder with extra environment variables.
func (fixture *replayFixture) run(directory string, extra []string, args ...string) checkResult {
	fixture.t.Helper()
	fixture.checks++
	// The files go into a folder of their own: one more file in a folder above the project would be a change there.
	timings := filepath.Join(fixture.base, "timings", fmt.Sprintf("%d.txt", fixture.checks))
	command := exec.Command(fixture.engine, append([]string{"check"}, args...)...)
	command.Dir = directory
	command.Env = append(append(slices.Clone(fixture.environment), "LOADWISE_CHECK_TIMINGS="+timings), extra...)
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr
	result := checkResult{}
	err := command.Run()
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		result.code = exit.ExitCode()
	case err != nil:
		fixture.t.Fatalf("the engine did not run: %v", err)
	}
	result.stdout = stdout.String()
	for line := range strings.SplitAfterSeq(stderr.String(), "\n") {
		note, isNote := strings.CutPrefix(line, replayDebugPrefix)
		switch {
		case isNote:
			result.notes = append(result.notes, strings.TrimSpace(note))
		case !strings.HasPrefix(line, engineDebugPrefix):
			result.stderr += line
		}
	}
	if recorded, err := os.ReadFile(timings); err == nil {
		result.replayed = slices.ContainsFunc(strings.Split(string(recorded), "\n"), func(line string) bool {
			return strings.HasPrefix(line, "replayed,")
		})
	}
	return result
}

func (fixture *replayFixture) check(args ...string) checkResult {
	fixture.t.Helper()
	return fixture.run(fixture.project, nil, args...)
}

// fresh is the check with every cache off: what a replayed result has to equal.
func (fixture *replayFixture) fresh(args ...string) checkResult {
	fixture.t.Helper()
	result := fixture.run(fixture.project, []string{"LOADWISE_NO_CACHE=1"}, args...)
	if result.replayed {
		fixture.t.Fatal("a check with LOADWISE_NO_CACHE=1 was replayed")
	}
	return result
}

// agrees fails the test when a check's result differs from a fresh scan of the project as it is now.
func (fixture *replayFixture) agrees(result checkResult, args ...string) {
	fixture.t.Helper()
	if fresh := fixture.fresh(args...); result.output() != fresh.output() {
		fixture.t.Fatalf("the check (replayed: %v, notes: %q) differs from a fresh scan.\n=== check\n%s\n=== fresh scan\n%s",
			result.replayed, result.notes, result.output(), fresh.output())
	}
}

// settled checks until the result of the project as it is now is in the store, and returns the last result.
func (fixture *replayFixture) settled(args ...string) checkResult {
	fixture.t.Helper()
	refusals := []string{}
	for range storeTries {
		result := fixture.check(args...)
		if result.replayed || result.stored() {
			return result
		}
		refusals = append(refusals, strings.Join(result.notes, "; "))
		time.Sleep(storePause)
	}
	fixture.t.Fatalf("the result was never stored: %q", refusals)
	return checkResult{}
}

// mustReplay asserts that the check is answered from the store with what a fresh scan prints.
func (fixture *replayFixture) mustReplay(args ...string) checkResult {
	fixture.t.Helper()
	result := fixture.check(args...)
	if !result.replayed {
		fixture.t.Fatalf("the check scanned, want it replayed: %q", result.notes)
	}
	fixture.agrees(result, args...)
	return result
}

// mustScan asserts that the check is not answered from the store, and that it prints what a fresh scan prints.
func (fixture *replayFixture) mustScan(args ...string) checkResult {
	fixture.t.Helper()
	result := fixture.check(args...)
	if result.replayed {
		fresh := fixture.fresh(args...)
		fixture.t.Fatalf("the check was replayed, want a scan (the replay equals a fresh scan: %v)", result.output() == fresh.output())
	}
	fixture.agrees(result, args...)
	return result
}

// entries are the stored results.
func (fixture *replayFixture) entries() []string {
	matches, _ := filepath.Glob(filepath.Join(fixture.base, "local", "loadwise-cache", "check-replay", "*.lwr"))
	return matches
}

func TestCheckReplaysAnUnchangedProject(t *testing.T) {
	for _, arguments := range [][]string{nil, {"--json"}, {"--only", "maint"}, {"src"}} {
		t.Run(strings.Join(append([]string{"check"}, arguments...), " "), func(t *testing.T) {
			for _, repository := range []bool{true, false} {
				fixture := newReplayFixture(t)
				if repository {
					fixture.commit()
				}
				first := fixture.settled(arguments...)
				if !strings.Contains(first.stdout, "long-parameter-list") {
					t.Fatalf("the fixture has no finding to lose:\n%s", first.output())
				}
				replayed := fixture.mustReplay(arguments...)
				if replayed.output() != first.output() {
					t.Errorf("the replay differs from the check it stores.\n=== stored\n%s\n=== replayed\n%s", first.output(), replayed.output())
				}
				fixture.mustReplay(arguments...)
				if len(fixture.entries()) != 1 {
					t.Errorf("the store holds %v, want one result", fixture.entries())
				}
			}
		})
	}
}

// keepTimes rewrites a file with content of the same length and puts its modification time back.
func (fixture *replayFixture) keepTimes(name string, content string) {
	fixture.t.Helper()
	path := fixture.path(name)
	before, err := os.Stat(path)
	if err != nil {
		fixture.t.Fatal(err)
	}
	if int64(len(content)) != before.Size() {
		fixture.t.Fatalf("the new content has %d bytes, the file %d", len(content), before.Size())
	}
	fixture.write(name, content)
	if err := os.Chtimes(path, before.ModTime(), before.ModTime()); err != nil {
		fixture.t.Fatal(err)
	}
}

// projectChange is one change to a project between two checks.
type projectChange struct {
	name   string
	change func(fixture *replayFixture)
	// replays: the check after the change may be answered from the store, because nothing it reads changed.
	replays bool
	// either: whether the check reads what changed is the engine's business; a replay must equal a fresh scan.
	either bool
}

var projectChanges = []projectChange{
	{name: "a tracked file is edited", change: func(fixture *replayFixture) {
		fixture.write("src/app.js", "const { add } = require(\"./util\");\n\nfunction send(to, from) {\n  return add(to, from);\n}\n\nmodule.exports = { send };\n")
	}},
	{name: "a tracked file is rewritten with the same bytes", change: func(fixture *replayFixture) {
		fixture.write("src/util.js", fixture.read("src/util.js"))
	}},
	{name: "a tracked file changes and keeps its size and modification time", change: func(fixture *replayFixture) {
		fixture.keepTimes("src/util.js", strings.Replace(fixture.read("src/util.js"), "const unused", "const UNUSED", 1))
	}},
	{name: "an untracked source file appears", change: func(fixture *replayFixture) {
		fixture.write("src/extra.js", "function many(a, b, c, d, e, f, g, h) {\n  return a;\n}\n\nmodule.exports = { many };\n")
	}},
	{name: "a file Git ignores appears in a source folder", change: func(fixture *replayFixture) {
		fixture.write("src/more.local", "ignored\n")
	}},
	{name: "a file Git ignores is edited in a source folder", change: func(fixture *replayFixture) {
		fixture.write("src/notes.local", "ignored and edited\n")
	}},
	{name: "a source file is renamed", change: func(fixture *replayFixture) { fixture.rename("src/extra.js", "src/renamed.js") }},
	{name: "a source file is deleted", change: func(fixture *replayFixture) { fixture.remove("src/renamed.js") }},
	{name: "a TypeScript file appears beside a JavaScript file", change: func(fixture *replayFixture) {
		fixture.write("src/util.ts", "export const twice = (value: number): number => value * 2;\n")
	}},
	{name: "a folder appears in the project", change: func(fixture *replayFixture) {
		if err := os.MkdirAll(fixture.path("src/empty"), 0o755); err != nil {
			fixture.t.Fatal(err)
		}
	}},
	{name: "a tsconfig.json appears in the project", change: func(fixture *replayFixture) {
		fixture.write("tsconfig.json", `{"compilerOptions":{"strict":true,"allowJs":true},"include":["src"]}`+"\n")
	}},
	{name: "the Loadwise config appears", change: func(fixture *replayFixture) {
		fixture.write("loadwise.config.json", `{"ignore":["src/util.ts"]}`+"\n")
	}},
	{name: "the Loadwise config is edited", change: func(fixture *replayFixture) {
		fixture.write("loadwise.config.json", `{"ignore":["src/util.js"]}`+"\n")
	}},
	{name: "a package appears in node_modules", either: true, change: func(fixture *replayFixture) {
		fixture.write("node_modules/known/package.json", `{"name":"known","version":"1.0.0","main":"index.js"}`+"\n")
		fixture.write("node_modules/known/index.js", "module.exports = 1;\n")
	}},
	{name: "a file nothing reads in node_modules is edited", either: true, change: func(fixture *replayFixture) {
		fixture.write("node_modules/known/index.js", "module.exports = 2;\n")
	}},
	{name: "a package.json appears above the project", change: func(fixture *replayFixture) {
		fixture.write(filepath.Join(fixture.home, "package.json"), `{"name":"above","private":true}`+"\n")
	}},
	{name: "a tsconfig.json appears above the project", either: true, change: func(fixture *replayFixture) {
		fixture.write(filepath.Join(fixture.home, "tsconfig.json"), `{"compilerOptions":{"strict":false}}`+"\n")
	}},
	{name: "a Loadwise config appears above the project", either: true, change: func(fixture *replayFixture) {
		fixture.write(filepath.Join(fixture.home, "loadwise.config.json"), `{"ignore":["**/app.js"]}`+"\n")
	}},
	{name: "an unrelated file appears far above the project", replays: true, change: func(fixture *replayFixture) {
		fixture.write(filepath.Join(fixture.base, "unrelated.txt"), "")
	}},
	{name: ".gitignore is edited", change: func(fixture *replayFixture) { fixture.write(".gitignore", "node_modules\n*.local\nsrc/app.js\n") }},
	{name: ".git/info/exclude is edited", change: func(fixture *replayFixture) { fixture.write(".git/info/exclude", "src/util.ts\n") }},
	{name: ".gitattributes appears", change: func(fixture *replayFixture) { fixture.write(".gitattributes", "*.js -text\n") }},
	{name: "the global Git ignore file is edited", change: func(fixture *replayFixture) {
		fixture.write(filepath.Join(fixture.base, "gitignore-global"), "*.swp\n*.ts\n")
	}},
	{name: "the global Git config is edited", change: func(fixture *replayFixture) {
		config := filepath.Join(fixture.base, "gitconfig")
		fixture.write(config, fixture.read(config)+"[core]\n\tignoreCase = false\n")
	}},
	{name: "a new file is added to the index", change: func(fixture *replayFixture) {
		fixture.write("src/staged.js", "module.exports = 0;\n")
		fixture.git("add", "src/staged.js")
	}},
	{name: "everything is committed", either: true, change: func(fixture *replayFixture) {
		fixture.git("add", "-A")
		fixture.git("commit", "-q", "-m", "more")
	}},
	{name: "the index is rewritten with the same entries", replays: true, change: func(fixture *replayFixture) {
		before := fixture.read(".git/index")
		fixture.git("update-index", "--index-version", "4")
		fixture.git("update-index", "--index-version", "2")
		fixture.git("status", "--porcelain")
		if fixture.read(".git/index") == before {
			fixture.t.Log("Git left the index file alone")
		}
	}},
	{name: "another branch of the same commit is checked out", either: true, change: func(fixture *replayFixture) {
		fixture.git("checkout", "-q", "-b", "other")
	}},
	{name: "a review verdict store appears", change: func(fixture *replayFixture) {
		fixture.write(filepath.Join(fixture.base, "local", "loadwise", "review-history", strings.Repeat("0", 64)+".agent", "note.txt"), "")
	}},
	{name: "a rule file of the Loadwise package is edited", change: func(fixture *replayFixture) {
		config := filepath.Join(fixture.base, "package", "polyglot", "maintainability", "sgconfig.yml")
		fixture.write(config, fixture.read(config)+"# edited\n")
	}},
}

func TestCheckScansAgainAfterAChange(t *testing.T) {
	fixture := newReplayFixture(t)
	polyglot := fixture.installAstGrep()
	if polyglot {
		fixture.write("src/tool.py", "import pdb\n\n\ndef run(a, b, c, d, e, f, g, h):\n    pdb.set_trace()\n    return a + b\n")
	}
	fixture.commit()
	fixture.settled()
	fixture.mustReplay()
	whole := t
	for _, change := range projectChanges {
		t.Run(change.name, func(t *testing.T) {
			fixture.t = t
			defer func() { fixture.t = whole }()
			if strings.Contains(change.name, "rule file") && !polyglot {
				t.Skip("ast-grep is not installed, so nothing reads the rule files")
			}
			fixture.settled()
			change.change(fixture)
			switch {
			case change.either:
				fixture.agrees(fixture.check())
			case change.replays:
				fixture.mustReplay()
			default:
				fixture.mustScan()
			}
		})
	}
}

func TestCheckStartedDifferentlyDoesNotShareAResult(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.commit()
	fixture.settled()
	fixture.mustReplay()
	variations := map[string]func() checkResult{
		"another option":          func() checkResult { return fixture.check("--json") },
		"a folder as argument":    func() checkResult { return fixture.check("src") },
		"NO_COLOR":                func() checkResult { return fixture.run(fixture.project, []string{"NO_COLOR=1"}) },
		"FORCE_COLOR":             func() checkResult { return fixture.run(fixture.project, []string{"FORCE_COLOR=1"}) },
		"an agent's variable":     func() checkResult { return fixture.run(fixture.project, []string{"LOADWISE_AGENT=1"}) },
		"an unknown variable":     func() checkResult { return fixture.run(fixture.project, []string{"SOMETHING_NEW=1"}) },
		"another folder to start": func() checkResult { return fixture.run(filepath.Join(fixture.project, "src"), nil) },
	}
	for name, run := range variations {
		if result := run(); result.replayed {
			t.Errorf("%s: the check was replayed from the result of a check started differently", name)
		}
	}
	unkeyed := fixture.run(fixture.project, []string{"OLDPWD=" + fixture.home, "SHLVL=9"})
	if !unkeyed.replayed {
		t.Errorf("the shell's own variables kept the check from being replayed: %q", unkeyed.notes)
	}
}

// The Node launcher gives every run that could ask it for something its own request file.
func TestCheckReplaysWhateverTheLauncherRequestFileIsCalled(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.commit()
	request := func(number int) []string {
		return []string{"LOADWISE_LAUNCHER_REQUEST=" + filepath.Join(fixture.base, "timings", fmt.Sprintf("request %d.json", number))}
	}
	var result checkResult
	for number := range storeTries {
		if result = fixture.run(fixture.project, request(number)); result.replayed {
			break
		}
		time.Sleep(storePause)
	}
	if !result.replayed {
		t.Fatalf("the check was never replayed: %q", result.notes)
	}
}

func TestCheckNeitherReplaysNorStoresWhenReplayIsOff(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.commit()
	for _, off := range []string{"LOADWISE_NO_CACHE=1", "CI=true", "LOADWISE_REPLAY=0"} {
		for range 2 {
			if result := fixture.run(fixture.project, []string{off}); result.replayed || len(result.notes) != 0 {
				t.Errorf("with %s the check was replayed or looked up: %q", off, result.notes)
			}
		}
	}
	if entries := fixture.entries(); len(entries) != 0 {
		t.Errorf("the store holds %v, want nothing", entries)
	}
	fixture.settled()
	stored := fixture.entries()
	for _, off := range []string{"LOADWISE_NO_CACHE=1", "CI=true"} {
		if result := fixture.run(fixture.project, []string{off}); result.replayed {
			t.Errorf("with %s a stored result was replayed", off)
		}
	}
	if entries := fixture.entries(); !slices.Equal(entries, stored) {
		t.Errorf("the store went from %v to %v", stored, entries)
	}
}

func TestCheckDoesNotStoreWhatItCannotRepeat(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.commit()
	fixture.write("src/app.js", fixture.read("src/app.js")+"\n")
	cases := map[string][]string{
		"an option that reads Git history": {"--uncommitted"},
		"an option that reads the index":   {"--staged"},
		"a usage error":                    {"--only", "no-such-checker"},
		"an option unknown to the engine":  {"--no-such-option"},
		"an option that asks the network":  {"--online"},
	}
	for name, arguments := range cases {
		for range 3 {
			if result := fixture.check(arguments...); result.replayed {
				t.Errorf("%s: the check was replayed", name)
			}
			time.Sleep(storePause)
		}
	}
	if entries := fixture.entries(); len(entries) != 0 {
		t.Errorf("the store holds %v, want nothing", entries)
	}
}

// With a split index the engine cannot read the index itself and has Git list the files, untracked ones included.
// Whether such a check is stored or not, a change must show.
func TestCheckWithAnIndexOnlyGitReadsNeverReplaysAStaleResult(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.commit()
	fixture.git("update-index", "--split-index")
	changes := []func(){
		func() {},
		func() { fixture.write("src/untracked.js", "function f(a, b, c, d, e, f, g) {\n  return a;\n}\n") },
		func() { fixture.write("src/app.js", "module.exports = {};\n") },
		func() { fixture.git("add", "src/untracked.js") },
		func() { fixture.remove("src/util.js") },
	}
	for _, change := range changes {
		change()
		for range 3 {
			fixture.agrees(fixture.check())
			time.Sleep(storePause)
		}
	}
}

// A rebuilt or reinstalled engine may print something else for the same project.
func TestAnotherEngineBuildDoesNotReplayAnOlderResult(t *testing.T) {
	fixture := newReplayFixture(t)
	binary, err := os.ReadFile(fixture.engine)
	if err != nil {
		t.Fatal(err)
	}
	name := "loadwise-engine"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	fixture.engine = filepath.Join(fixture.base, "bin", name)
	install := func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(fixture.engine), 0o755); err != nil {
			t.Fatal(err)
		}
		// Windows can hold the file of a program for a moment after the program has ended.
		err := os.WriteFile(fixture.engine, binary, 0o755)
		for deadline := time.Now().Add(10 * time.Second); err != nil && time.Now().Before(deadline); {
			time.Sleep(50 * time.Millisecond)
			err = os.WriteFile(fixture.engine, binary, 0o755)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	install()
	fixture.settled()
	fixture.mustReplay()
	install()
	if result := fixture.check(); result.replayed {
		t.Error("the check was replayed by an engine installed after the result was stored")
	}
}

// Checks of one project at the same time each print the right result, and leave a result that replays.
func TestChecksAtTheSameTimeAgree(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.commit()
	fresh := fixture.fresh()
	const together = 4
	for range 2 {
		results := make(chan checkResult, together)
		for range together {
			go func() {
				command := exec.Command(fixture.engine, "check")
				command.Dir = fixture.project
				command.Env = fixture.environment
				var stdout strings.Builder
				command.Stdout = &stdout
				_ = command.Run()
				results <- checkResult{stdout: stdout.String(), code: command.ProcessState.ExitCode()}
			}()
		}
		for range together {
			if result := <-results; result.stdout != fresh.stdout || result.code != fresh.code {
				t.Fatalf("a check run beside others printed something else.\n=== check\n%s\n=== fresh scan\n%s", result.output(), fresh.output())
			}
		}
	}
	fixture.settled()
	fixture.mustReplay()
}

// editorSignalDirectory is the folder in which an editor watching the project registers its signal files
// (signalDirectory of internal/checkrun).
func editorSignalDirectory(fixture *replayFixture) (string, bool) {
	project, err := filepath.EvalSymlinks(fixture.project)
	if err != nil {
		return "", false
	}
	temporary, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		return "", false
	}
	user := strconv.Itoa(os.Getuid())
	if runtime.GOOS == "windows" {
		project, user = strings.ToLower(project), os.Getenv("USERPROFILE")
	}
	key := sha256.Sum256([]byte(user + "\x00" + project))
	return filepath.Join(temporary, "loadwise-"+hex.EncodeToString(key[:])), true
}

// A check asks a listening editor to refresh by deleting its signal file; a replayed check must do the same.
func TestAReplayedCheckStillTellsTheEditor(t *testing.T) {
	fixture := newReplayFixture(t)
	fixture.commit()
	fixture.settled()
	signals, ok := editorSignalDirectory(fixture)
	if !ok {
		t.Skip("the signal folder of the project cannot be named here")
	}
	if err := os.MkdirAll(signals, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(signals) })
	signal := filepath.Join(signals, "watch-"+strings.Repeat("0", 32))
	listening := func() bool {
		t.Helper()
		if err := os.WriteFile(signal, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_ = fixture.settled()
		_, err := os.Stat(signal)
		return err == nil
	}
	if listening() {
		t.Skip("a scan does not find the signal folder this test made, so a replay cannot be compared with it")
	}
	if err := os.WriteFile(signal, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if result := fixture.check(); !result.replayed {
		t.Fatalf("the check scanned, want it replayed: %q", result.notes)
	}
	if _, err := os.Stat(signal); err == nil {
		t.Error("the replayed check left the editor's signal file, a scan removes it")
	}
}
