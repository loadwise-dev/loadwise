package finish

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/golden"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// diskSources reads files the way readFileSync(file, 'utf8') decodes them.
type diskSources struct{}

func (diskSources) Read(absolute string) (string, bool) {
	raw, err := os.ReadFile(absolute)
	if err != nil {
		return "", false
	}
	return decodeUTF8(raw), true
}

func (diskSources) Tree(string) *ast.SourceFile { return nil }

func decodeUTF8(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	runes := make([]rune, 0, len(raw))
	for len(raw) > 0 {
		character, size := utf8.DecodeRune(raw)
		runes = append(runes, character)
		raw = raw[size:]
	}
	return string(runes)
}

func diskRealpath(path string) (string, bool) {
	if _, err := os.Lstat(path); err != nil {
		return "", false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	return real, true
}

func testEnv(cwd string) *Env {
	temp, _ := diskRealpath(os.TempDir())
	home, _ := os.UserHomeDir()
	home, _ = diskRealpath(home)
	return &Env{
		HomeRoot: home,
		Cwd:      cwd,
		Path:     nodepath.Win32,
		Sources:  diskSources{},
		Realpath: diskRealpath,
		FS:       osvfs.FS(),
		TempDir:  os.TempDir(),
		TempRoot: temp,
	}
}

// recorded is one recorded call with the process it ran in.
type recorded struct {
	*golden.Call
	process *golden.Process
}

// parent is the recorded call this one ran inside, or nil.
func (r recorded) parent() *golden.Call {
	for _, call := range r.process.Calls {
		if call.Seq == r.Parent {
			return call
		}
	}
	return nil
}

// settings is the LoadwiseSettings the process made last before this call.
func (r recorded) settings(env *Env) *Settings {
	var input *golden.Settings
	for _, call := range r.process.Calls {
		if call.Seq > r.Seq {
			break
		}
		if call.Name == "shared/config.js#createSettings" {
			input, _ = call.Returned.(*golden.Settings)
		}
	}
	if input == nil {
		return nil
	}
	return NewSettings(env, settingsInput(input))
}

func settingsInput(recorded *golden.Settings) SettingsInput {
	input := SettingsInput{}
	for _, item := range arrayOf(recorded.Input.Get("chain")) {
		layer, _ := item.(*jsv.Object)
		if layer == nil {
			continue
		}
		input.Chain = append(input.Chain, ConfigLayer{
			Filename:  layer.Str("filename"),
			Directory: layer.Str("directory"),
			Config:    layer.Object("config"),
		})
	}
	input.CLIIgnore = stringsOf(recorded.Input.Get("cliIgnore"))
	input.ShowUnprovenRulesVariable = recorded.Input.Str("showUnprovenRulesVariable")
	return input
}

var loadedRuns = map[string]*golden.Run{}

// loadRun loads a recording run once per test binary. Tests clone what they mutate.
func loadRun(dir string) (*golden.Run, error) {
	if run, ok := loadedRuns[dir]; ok {
		return run, nil
	}
	run, err := golden.LoadRun(dir)
	if err == nil {
		loadedRuns[dir] = run
	}
	return run, err
}

// cloned is a deep copy of a recorded findings array or report.
func cloned(value jsv.Value) jsv.Value { return jsv.Clone(value) }

// eachRecordedCall runs check on every recorded call of the stage, in every recording run under LOADWISE_FINISH_GOLDEN.
func eachRecordedCall(t *testing.T, stage string, check func(t *testing.T, call recorded)) {
	t.Helper()
	if eachRecording(t, stage, check) == 0 {
		t.Fatalf("no recorded calls of %s", stage)
	}
}

// eachRecording is eachRecordedCall for a stage only newer recordings hold: it returns how many calls it checked.
func eachRecording(t *testing.T, stage string, check func(t *testing.T, call recorded)) int {
	t.Helper()
	root := golden.Root()
	if root == "" {
		t.Skipf("%s is not set", golden.RootVariable)
	}
	runs, err := golden.Runs(root)
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, name := range runs {
		run, err := loadRun(filepath.Join(root, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		for _, process := range run.Processes {
			for _, call := range process.Find(stage) {
				total++
				t.Run(name+"/"+process.PID+"/"+strconv.Itoa(call.Seq), func(t *testing.T) {
					check(t, recorded{Call: call, process: process})
				})
			}
		}
	}
	t.Logf("%d recorded calls of %s", total, stage)
	return total
}

// sameJSON fails the test when the two values do not stringify identically.
func sameJSON(t *testing.T, what string, got, want jsv.Value) {
	t.Helper()
	gotText, _ := jsv.Stringify(got, 0)
	wantText, _ := jsv.Stringify(want, 0)
	if gotText != wantText {
		t.Errorf("%s differs\n got: %s\nwant: %s", what, clip(gotText), clip(wantText))
	}
}

func clip(text string) string {
	if len(text) > 2000 {
		return text[:2000] + "..."
	}
	return text
}
