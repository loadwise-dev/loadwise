package editorserver

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

type testSettings struct{ layer settingsLayer }

func customSettings(layer map[string]any) *testSettings { return &testSettings{layer} }

func (s *testSettings) current() settings { return mergedSettings(s.layer) }

// scanRecord is a session whose callbacks are recorded. Its fields belong to the loop.
type scanRecord struct {
	*testSession
	errors, gaps []string
	reports      int
	// status, when set, runs on every status change.
	status func()
}

// newScan is newTestSession with chosen settings; the server's own CLI is the fake engine.
func newScan(t *testing.T, files map[string]string, current func() settings) *scanRecord {
	t.Helper()
	made := &scanRecord{testSession: newTestSession(t, files)}
	made.loop.do(func() {
		made.session.settings = current
		made.session.logError = func(text string) { made.errors = append(made.errors, text) }
		made.session.onFailure = func(gap string, _ *configProblem) { made.gaps = append(made.gaps, gap) }
		made.session.onReports = func() { made.reports++ }
		made.session.onStatus = func() {
			if made.status != nil {
				made.status()
			}
		}
	})
	return made
}

func (s *scanRecord) scanNow() {
	s.t.Helper()
	var done <-chan bool
	s.loop.do(func() { done = s.session.scanNow(nil) })
	awaitSignal(s.t, "the scan", done)
}

func (s *scanRecord) kept() (reports int, errors, gaps []string) {
	s.loop.do(func() {
		reports, errors, gaps = len(s.session.reportList), slices.Clone(s.errors), slices.Clone(s.gaps)
	})
	return reports, errors, gaps
}

// projectCli writes a script standing in for a project's own Loadwise, which Node runs.
func projectCli(t *testing.T, script string) string {
	t.Helper()
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	filename := filepath.Join(t.TempDir(), "cli.cjs")
	if err := os.WriteFile(filename, []byte(script), 0o666); err != nil {
		t.Fatal(err)
	}
	return filename
}

func encoded(t *testing.T, value any) string {
	t.Helper()
	text, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}

var plainJavaScript = map[string]string{"package.json": `{"private":true}`, "index.js": "export const value = 1;\n"}

func withFiles(extra map[string]string) map[string]string {
	files := map[string]string{}
	for _, group := range []map[string]string{plainJavaScript, extra} {
		for name, text := range group {
			files[name] = text
		}
	}
	return files
}

func printing(t *testing.T, note string, report map[string]any, exit string) string {
	script := "console.log(" + encoded(t, encoded(t, report)) + ");"
	if note != "" {
		script = "console.error(" + encoded(t, note) + ");" + script
	}
	return script + "process.exitCode = " + exit + ";"
}

func TestIncompleteCoverageWarnings(t *testing.T) {
	empty := map[string]any{"findings": []any{}}
	missingConfig := map[string]any{"status": "incomplete", "reason": noSourceConfigReason}
	for _, test := range []struct {
		name, note, config, exit string
		report                   map[string]any
		files                    map[string]string
		gaps                     []string
		reports                  int
	}{
		{"an older CLI skipped files", "Some files were skipped.", `["perf","maint"]`, "2",
			map[string]any{"performance": empty, "maintainability": empty}, plainJavaScript, []string{"Some files were skipped."}, 2},
		{"an older CLI had a failed checker", "Performance checker failed.", `["perf","maint"]`, "2",
			map[string]any{"performance": nil, "maintainability": empty}, plainJavaScript, []string{""}, 1},
		{"no script went unchecked", "No tsconfig.json or jsconfig.json was found.", `["perf","a11y"]`, "0",
			map[string]any{"performance": nil, "accessibility": nil, "_coverage": map[string]any{"performance": missingConfig,
				"accessibility": map[string]any{"status": "not-applicable", "reason": "no-frontend-sources"}}},
			map[string]string{"types.d.ts": "export declare const count: number;", "main.cpp": "int main() {}"}, nil, 0},
		{"a markup report left scripts out", "The performance checker read only markup and left out index.js.", `["perf"]`, "0",
			map[string]any{"performance": empty, "_coverage": map[string]any{"performance": missingConfig}},
			map[string]string{"index.html": "<p>Hello</p>", "index.js": "export const count = 1;"},
			[]string{"The performance checker read only markup and left out index.js."}, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			cli := projectCli(t, printing(t, test.note, test.report, test.exit))
			files := map[string]string{"loadwise.config.json": `{"checkers":` + test.config + `}`}
			for name, text := range test.files {
				files[name] = text
			}
			s := newScan(t, files, customSettings(map[string]any{"cli": cli, "useProjectCheckers": true}).current)
			s.scanNow()
			reports, errors, gaps := s.kept()
			if !slices.Equal(gaps, test.gaps) || reports != test.reports {
				t.Errorf("gaps %q, %d reports, errors %q", gaps, reports, errors)
			}
			if test.name == "no script went unchecked" {
				writeFiles(t, s.root, map[string]string{"index.ts": "export const count = 1;"})
				s.scanNow()
				if _, _, gaps := s.kept(); !slices.Equal(gaps, []string{test.note}) {
					t.Errorf("after a script appeared: %q", gaps)
				}
			}
		})
	}
}

func TestSecondSaveLetsTheReplacementScanPublish(t *testing.T) {
	cli := projectCli(t, `console.log(JSON.stringify({performance:{findings:[]}}));`)
	s := newScan(t, withFiles(map[string]string{"loadwise.config.json": `{"checkers":["perf"]}`}),
		customSettings(map[string]any{"cli": cli, "useProjectCheckers": true}).current)
	var published []int
	scans, running := 0, false
	finished := make(chan struct{})
	autosave := make(chan struct{})
	stopped := false
	save := func() { s.session.schedule(scheduleOptions{sourceEditsOnly: true}) }
	s.loop.do(func() {
		s.session.onReports = func() {
			published = append(published, scans)
			if !stopped {
				stopped = true
				close(autosave)
			}
		}
		s.status = func() {
			if running == s.session.isScanning() {
				return
			}
			running = s.session.isScanning()
			if !running {
				if scans == 3 {
					close(finished)
				}
				return
			}
			scans++
			if scans <= 2 {
				save()
			}
			if scans == 1 {
				// Saves faster than the debounce must not push the replacement back for ever.
				go func() {
					for {
						select {
						case <-autosave:
							return
						case <-time.After(debounce / 2):
							s.loop.post(save)
						}
					}
				}()
			}
		}
		s.session.scanNow(nil)
	})
	awaitSignal(t, "three scans", finished)
	s.loop.do(func() {
		if !slices.Equal(published, []int{2, 3}) {
			t.Errorf("published by scans %v", published)
		}
	})
}

func TestSkippedAndDisabledCheckersClearInOneNotification(t *testing.T) {
	names := []string{"performance", "reliability", "maintainability", "security", "accessibility"}
	script := func(skipped ...string) string {
		report := map[string]any{}
		for _, name := range names {
			report[name] = map[string]any{"findings": []any{}}
			if slices.Contains(skipped, name) {
				report[name] = nil
			}
		}
		return printing(t, "", report, "0")
	}
	cli := projectCli(t, script())
	options := customSettings(map[string]any{"cli": cli})
	s := newScan(t, plainJavaScript, options.current)
	for _, step := range []struct {
		prepare func()
		reports int
	}{
		{func() {}, len(names)},
		{func() {
			if err := os.WriteFile(cli, []byte(script("performance", "reliability")), 0o666); err != nil {
				t.Fatal(err)
			}
		}, len(names) - 2},
		{func() { s.loop.do(func() { options.layer["enabled"] = false }) }, 0},
	} {
		step.prepare()
		s.loop.do(func() { s.reports = 0 })
		s.scanNow()
		reports, errors, _ := s.kept()
		notifications := 0
		s.loop.do(func() { notifications = s.reports })
		if reports != step.reports || len(errors) != 0 || step.reports < len(names) && notifications != 1 {
			t.Errorf("%d reports, want %d; %d notifications; %q", reports, step.reports, notifications, errors)
		}
	}
}

func TestMissingAndCrashingProjectClis(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "moved", "loadwise.js")
	const byName = "loadwise.cli setting names a file that does not exist"
	for _, test := range []struct {
		name    string
		layer   map[string]any
		problem string
	}{
		{"a user setting that names no file", map[string]any{"cli": missing}, byName},
		{"a removed project CLI falls back", map[string]any{"cli": missing, "cliFromProject": true}, ""},
		{"a crash", map[string]any{"cli": "crash"}, "checker crashed on startup"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if test.layer["cli"] == "crash" {
				test.layer["cli"] = projectCli(t, "throw new Error('checker crashed on startup');\n")
			}
			s := newScan(t, plainJavaScript, customSettings(test.layer).current)
			s.scanNow()
			reports, errors, _ := s.kept()
			if test.problem == "" {
				if len(errors) != 0 || reports == 0 {
					t.Errorf("%d reports, %q", reports, errors)
				}
				return
			}
			if len(errors) == 0 || reports != 0 {
				t.Errorf("%d reports, %q", reports, errors)
			}
			for _, message := range errors {
				if !strings.Contains(message, test.problem) || strings.Contains(message, "unexpected end of JSON") {
					t.Errorf("%q", message)
				}
			}
		})
	}
}

func TestDisposedSessionStartsNoScan(t *testing.T) {
	s := newTestSession(t, plainJavaScript)
	var done <-chan bool
	s.loop.do(func() {
		done = s.session.scanNow(nil)
		s.session.dispose()
	})
	awaitSignal(t, "the disposed scan", done)
	s.loop.do(func() {
		if s.session.isScanning() {
			t.Error("still scanning")
		}
	})
	if s.runs("check") != 0 {
		t.Error("a scan started")
	}
}

// stalledProbe makes chosen directory walks wait until released, and counts every walk.
type stalledProbe struct {
	entered chan int
	release []chan struct{}
}

func stallProbes(t *testing.T, stalls int) *stalledProbe {
	t.Helper()
	made := &stalledProbe{entered: make(chan int, 20)}
	for range stalls {
		made.release = append(made.release, make(chan struct{}))
	}
	original := probeFolder
	// Each walk takes its number as it starts; the session starts them on the loop, one at a time.
	numbers := make(chan int, 20)
	for number := range 20 {
		numbers <- number
	}
	probeFolder = func(_ context.Context, root string, includeKotlin bool) (*folderInputs, error) {
		number := <-numbers
		made.entered <- number
		if number < len(made.release) {
			<-made.release[number]
		}
		return original(context.Background(), root, includeKotlin)
	}
	t.Cleanup(func() {
		for _, release := range made.release {
			select {
			case <-release:
			default:
				close(release)
			}
		}
		probeFolder = original
	})
	return made
}

func (p *stalledProbe) none(t *testing.T, what string) {
	t.Helper()
	select {
	case <-p.entered:
		t.Error(what)
	case <-time.After(3 * debounce):
	}
}

func (s *scanRecord) save(options scheduleOptions) {
	s.loop.do(func() { s.session.schedule(options) })
}

func TestRepeatedSavesReuseAPendingProbeAndFileSetChangesReplaceIt(t *testing.T) {
	for _, replaced := range []bool{false, true} {
		probes := stallProbes(t, 1)
		s := newScan(t, plainJavaScript, func() settings { return mergedSettings() })
		s.save(scheduleOptions{savedSource: "orders.ts"})
		awaitSignal(t, "the walk", probes.entered)
		s.save(scheduleOptions{savedSource: "orders.ts", filesAddedOrRemoved: replaced})
		if replaced {
			awaitSignal(t, "the replacement walk", probes.entered)
			waitFor(t, "the replacement scan to finish", func() bool { return s.runs("check") == 1 })
		} else {
			probes.none(t, "an ordinary save walked the folder again")
		}
		close(probes.release[0])
		waitFor(t, "the scan", func() bool { return s.runs("check") >= 1 })
	}
}

func waitFor(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.Now().Add(longWait)
	for !ready() {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOnlyOneReplacementProbeStaysOutstanding(t *testing.T) {
	probes := stallProbes(t, maxOutstandingWorkspaceProbes)
	s := newScan(t, plainJavaScript, func() settings { return mergedSettings() })
	invalidate := func() { s.save(scheduleOptions{filesAddedOrRemoved: true}) }
	for range maxOutstandingWorkspaceProbes {
		invalidate()
		awaitSignal(t, "a walk", probes.entered)
	}
	for range 3 {
		invalidate()
		probes.none(t, "an invalidated scan started a walk beyond the limit")
	}
	close(probes.release[0])
	awaitSignal(t, "the newest walk", probes.entered)
	waitFor(t, "the newest scan", func() bool { return s.runs("check") == 1 })
	probes.none(t, "more than the newest requested walk started")
}

func TestSavesDuringDiscoveryKeepTheReplacementScan(t *testing.T) {
	for _, scenario := range []string{"initial", "replacement", "newKind"} {
		t.Run(scenario, func(t *testing.T) {
			probes := stallProbes(t, 1)
			s := newScan(t, plainJavaScript, func() settings { return mergedSettings() })
			scans, running := 0, false
			var completed []int
			s.loop.do(func() {
				s.session.onSuccess = func() { completed = append(completed, scans) }
				s.status = func() {
					if running == s.session.isScanning() {
						return
					}
					if running = s.session.isScanning(); running {
						scans++
						if scenario != "initial" && scans == 1 {
							s.session.schedule(scheduleOptions{sourceEditsOnly: true})
						}
					}
				}
				s.session.scanNow(nil)
			})
			awaitSignal(t, "the walk", probes.entered)
			done := func(want ...int) {
				t.Helper()
				waitFor(t, "a completed scan", func() (ready bool) {
					s.loop.do(func() { ready = len(completed) > 0 })
					return ready
				})
				s.loop.do(func() {
					if !slices.Equal(completed, want) {
						t.Errorf("completed scans %v, want %v", completed, want)
					}
				})
			}
			if scenario == "newKind" {
				// The cancelled first scan's walk is still pending; a new kind of file must not wait for it.
				waitFor(t, "the replacement to wait on the walk", func() (ready bool) {
					s.loop.do(func() { ready = scans == 2 })
					return ready
				})
				s.save(scheduleOptions{savedSource: "new.ts", sourceEditsOnly: true})
				awaitSignal(t, "a fresh walk", probes.entered)
				done(3)
				return
			}
			s.save(scheduleOptions{sourceEditsOnly: true})
			close(probes.release[0])
			if scenario == "initial" {
				time.Sleep(debounce / 2)
				s.save(scheduleOptions{sourceEditsOnly: true})
			}
			done(2)
		})
	}
}

func TestPolyglotSecurityRefreshesBeforeKotlinReliability(t *testing.T) {
	s := newScan(t, map[string]string{"loadwise.config.json": `{"checkers":["sec","rel"]}`, "sample.py": `print("sample")`,
		"sample.kt": "fun sample() = Unit"}, customSettings(map[string]any{"useProjectCheckers": true}).current)
	s.scanNow()
	var order []string
	for _, line := range strings.Split(strings.TrimSpace(runsText(t, s.runLog)), "\n") {
		if name, _, _ := strings.Cut(line, " "); strings.HasSuffix(name, "-polyglot") {
			order = append(order, name)
		}
	}
	if !slices.Equal(order, []string{"sec-polyglot", "rel-polyglot"}) {
		t.Errorf("%q", order)
	}
}

func runsText(t *testing.T, filename string) string {
	t.Helper()
	text, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	return string(text)
}
