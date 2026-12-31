package editorserver

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	packName   = "team.loadwise-rules.json"
	packRuleID = "project-team--no-legacy"
	packText   = `{"version":1,"namespace":"team","rules":[{"id":"no-legacy","kind":"forbid-static-import","module":"legacy","message":"Use the supported package."}]}`
	longWait   = 30 * time.Second
)

func awaitSignal[Value any](t *testing.T, what string, signal <-chan Value) Value {
	t.Helper()
	select {
	case value := <-signal:
		return value
	case <-time.After(longWait):
		t.Fatal("timed out waiting for " + what)
		panic(what)
	}
}

func checkersOf(t *testing.T, root string) ([]string, error) {
	t.Helper()
	return readProjectCheckers(context.Background(), root, nil)
}

func TestProjectPolicyPrefersJSONOverJSONC(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"loadwise.config.jsonc": `{ "checkers": ["sec"] } // security only`})
	for _, want := range []string{"sec", "perf"} {
		checkers, err := checkersOf(t, root)
		if err != nil || !slices.Equal(checkers, []string{want}) {
			t.Fatalf("%v %v, want %s", checkers, err, want)
		}
		writeFiles(t, root, map[string]string{"loadwise.config.json": `{"checkers":["perf"]}`})
	}
}

func TestProjectPolicyValidatesItsRulePacks(t *testing.T) {
	root := t.TempDir()
	settings := func(extra string) string {
		return `{"checkers":["maint"],"rulePacks":["` + packName + `"]` + extra + `}`
	}
	for _, test := range []struct{ config, pack, problem string }{
		{settings(`,"rules":{"` + packRuleID + `":"off"}`), packText, ""},
		{settings(`,"rules":{"project-team--missing":"off"}`), packText, `unknown rule id "project-team--missing" in rules`},
		{settings(`,"overrides":[{"files":["*.ts"],"rules":{"project-team--missing":"off"}}]`), packText, `unknown rule id "project-team--missing" in overrides`},
		{settings(""), packText + strings.Repeat(" ", 1024*1024), "at most 1 MiB"},
		{settings(""), "", "cannot find rule pack"},
	} {
		writeFiles(t, root, map[string]string{"loadwise.config.json": test.config, packName: test.pack})
		if test.pack == "" {
			if err := os.Remove(filepath.Join(root, packName)); err != nil {
				t.Fatal(err)
			}
		}
		checkers, err := checkersOf(t, root)
		if test.problem == "" {
			if err != nil || !slices.Equal(checkers, []string{"maint"}) {
				t.Errorf("%s: %v %v", test.config, checkers, err)
			}
		} else if err == nil || !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(test.problem)) {
			t.Errorf("%s: %v, want %q", test.config, err, test.problem)
		}
	}
}

func TestProjectPolicyInheritsOnlyInsideTheProject(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "shop")
	writeFiles(t, base, map[string]string{
		"outside.json":              `{"checkers":["sec"]}`,
		"shop/loadwise.config.json": `{"extends":"../outside.json"}`,
	})
	if _, err := checkersOf(t, root); err == nil || !strings.Contains(err.Error(), "outside the editor project") {
		t.Errorf("%v", err)
	}
	// A repository around the workspace holds shared settings, up to the size an editor reads.
	if err := os.Mkdir(filepath.Join(base, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if checkers, err := checkersOf(t, root); err != nil || !slices.Equal(checkers, []string{"sec"}) {
		t.Errorf("%v %v", checkers, err)
	}
	writeFiles(t, base, map[string]string{"outside.json": strings.Repeat(" ", 256*1024) + `{"checkers":["sec"]}`})
	if _, err := checkersOf(t, root); err == nil || !strings.Contains(err.Error(), "exceeds the limit of 256 KiB") {
		t.Errorf("%v", err)
	}
}

// stalledPolicy makes every policy read wait until released, and counts them.
func stalledPolicy(t *testing.T) (entered chan struct{}, release func()) {
	t.Helper()
	entered = make(chan struct{}, 10)
	blocked := make(chan struct{})
	original := projectCheckersOf
	projectCheckersOf = func(ctx context.Context, root string, onFiles func([]string)) ([]string, error) {
		entered <- struct{}{}
		<-blocked
		// The stalled read ignores its cancellation, as an OS request does.
		return original(context.Background(), root, nil)
	}
	released := false
	release = func() {
		if !released {
			released = true
			close(blocked)
		}
	}
	t.Cleanup(func() {
		release()
		projectCheckersOf = original
	})
	return entered, release
}

func TestSecondPolicyReadWaitsForTheCancelledOneAndReadsFreshSettings(t *testing.T) {
	s := newTestSession(t, map[string]string{"loadwise.config.json": `{"checkers":["sec"]}`})
	entered, release := stalledPolicy(t)
	cancelled, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := s.session.projectCheckers(cancelled)
		first <- err
	}()
	awaitSignal(t, "the first read", entered)
	cancel()
	if err := awaitSignal(t, "the cancelled read", first); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	second := make(chan []string, 1)
	go func() {
		checkers, _ := s.session.projectCheckers(context.Background())
		second <- checkers
	}()
	select {
	case <-entered:
		t.Fatal("a second read started beside the outstanding one")
	case <-time.After(300 * time.Millisecond):
	}
	writeFiles(t, s.root, map[string]string{"loadwise.config.json": `{"checkers":["maint"]}`})
	release()
	if checkers := awaitSignal(t, "the second read", second); !slices.Equal(checkers, []string{"maint"}) {
		t.Errorf("%v", checkers)
	}
	if len(entered) != 1 {
		t.Errorf("%d later reads", len(entered))
	}
}

func TestAPolicyReadAfterACancelledOneSeesTheNewParent(t *testing.T) {
	s := newTestSession(t, map[string]string{"loadwise.config.json": `{"extends":"shared.json"}`,
		"shared.json": `{"checkers":["sec"]}`})
	entered, release := stalledPolicy(t)
	cancelled, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() {
		_, err := s.session.projectCheckers(cancelled)
		first <- err
	}()
	awaitSignal(t, "the first read", entered)
	cancel()
	if err := awaitSignal(t, "the cancelled read", first); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	writeFiles(t, s.root, map[string]string{"shared.json": `{"checkers":["maint"]}`})
	release()
	if checkers, err := s.session.projectCheckers(context.Background()); err != nil || !slices.Equal(checkers, []string{"maint"}) {
		t.Errorf("%v %v", checkers, err)
	}
}

func TestCancelledPolicyReadDoesNotDelayAScanWithoutProjectCheckers(t *testing.T) {
	options := customSettings(map[string]any{"useProjectCheckers": true})
	s := newScan(t, map[string]string{"loadwise.config.json": `{"checkers":["sec"]}`}, options.current)
	entered, _ := stalledPolicy(t)
	s.loop.do(func() { s.session.schedule(scheduleOptions{restart: true}) })
	awaitSignal(t, "the stalled read", entered)
	s.loop.do(func() { options.layer["useProjectCheckers"] = false })
	var followup <-chan bool
	s.loop.do(func() { followup = s.session.scanNow(nil) })
	awaitSignal(t, "the scan that reads no policy", followup)
}

func TestManualScansRecheckReadinessAtTheQueuedStart(t *testing.T) {
	reads := 0
	s := newScan(t, nil, func() settings {
		reads++
		return mergedSettings(settingsLayer{"enabled": false})
	})
	ready := true
	var pending <-chan bool
	s.loop.do(func() {
		pending = s.session.scanNow(func() bool { return ready })
		ready = false
	})
	if awaitSignal(t, "the refused scan", pending) || reads != 0 {
		t.Fatalf("an unready scan ran, %d reads", reads)
	}
	s.loop.do(func() {
		ready = true
		pending = s.session.scanNow(func() bool { return ready })
	})
	if !awaitSignal(t, "the ready scan", pending) || reads != 1 {
		t.Errorf("%d reads", reads)
	}
}
