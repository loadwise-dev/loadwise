package plan

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
)

// capturedProcess is one Node process of a captured run: its command line and the requests it sent, in order.
type capturedProcess struct {
	Argv     []string
	Cwd      string
	Requests [][]byte
}

// readCapturedRun reads a folder of <pid>-process.json and <pid>-NNN.json files that run.cjs wrote.
func readCapturedRun(t testing.TB, folder string) (check *capturedProcess, children []*capturedProcess) {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	byPid := map[string]*capturedProcess{}
	process := func(pid string) *capturedProcess {
		if byPid[pid] == nil {
			byPid[pid] = &capturedProcess{}
		}
		return byPid[pid]
	}
	names := []string{}
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	for _, name := range names {
		pid, rest, found := strings.Cut(strings.TrimSuffix(name, ".json"), "-")
		if !found || !strings.HasSuffix(name, ".json") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}
		var recorded struct {
			Argv    []string        `json:"argv"`
			Cwd     string          `json:"cwd"`
			Request json.RawMessage `json:"request"`
		}
		switch {
		case rest == "process":
			if err := json.Unmarshal(contents, &recorded); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			process(pid).Argv, process(pid).Cwd = recorded.Argv, recorded.Cwd
		case rest != "exit" && rest != "stopped" && strings.Trim(rest, "0123456789") == "":
			if err := json.Unmarshal(contents, &recorded); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			process(pid).Requests = append(process(pid).Requests, recorded.Request)
		}
	}
	for _, recorded := range byPid {
		if len(recorded.Argv) > 0 && recorded.Argv[0] == "check" {
			check = recorded
		} else if len(recorded.Requests) > 0 {
			children = append(children, recorded)
		}
	}
	return check, children
}

// capturedPackageRoot is the packageRoot the captured requests name.
func capturedPackageRoot(children []*capturedProcess) string {
	for _, child := range children {
		for _, request := range child.Requests {
			var envelope struct {
				PackageRoot string `json:"packageRoot"`
			}
			if json.Unmarshal(request, &envelope) == nil && envelope.PackageRoot != "" {
				return envelope.PackageRoot
			}
		}
	}
	return ""
}

func emptyEnvironment(string) string { return "" }

// requestKinds names each request for a report: markup, program or maint.
func requestKind(request []byte) string {
	var envelope struct {
		Jobs  []json.RawMessage `json:"jobs"`
		Scans []struct {
			Kind string `json:"kind"`
		} `json:"scans"`
	}
	if json.Unmarshal(request, &envelope) != nil {
		return "invalid"
	}
	if len(envelope.Scans) > 0 {
		return envelope.Scans[0].Kind
	}
	return "program"
}

// compareRun plans the captured check and compares each child's requests; it returns one status per request kind.
func compareRun(t *testing.T, folder string, environment func(string) string) map[string]string {
	t.Helper()
	check, children := readCapturedRun(t, folder)
	if check == nil {
		t.Fatal("no check process captured")
	}
	options := Options{PackageRoot: capturedPackageRoot(children)}
	plan, err := options.Build(check.Cwd, check.Argv, environment)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	t.Logf("timings: %v", plan.Timings)
	statuses := map[string]string{}
	for _, captured := range children {
		index := slices.IndexFunc(plan.Children, func(child Child) bool { return slices.Equal(child.Argv, captured.Argv) })
		if len(captured.Argv) == 0 {
			// Some captures lost the source child's argv; it is the one child that sends program requests.
			index = slices.IndexFunc(plan.Children, func(child Child) bool {
				return child.Argv[0] != "maint" && (len(child.Requests) > 0 || child.Err != nil)
			})
		}
		if index < 0 {
			t.Errorf("no planned child %q", captured.Argv)
			for _, request := range captured.Requests {
				statuses[requestKind(request)] = "missing child"
			}
			continue
		}
		planned := plan.Children[index]
		if planned.Err != nil {
			t.Errorf("child %q failed: %v", captured.Argv, planned.Err)
		}
		for position, want := range captured.Requests {
			kind := requestKind(want)
			if position >= len(planned.Requests) {
				t.Errorf("child %q: request %d (%s) not planned", captured.Argv, position, kind)
				statuses[kind] = "not planned"
				continue
			}
			if difference := compareRequests(want, planned.Requests[position], true); difference != "" {
				t.Errorf("child %q, %s request: %s", captured.Argv, kind, difference)
				statuses[kind] = "differs"
				continue
			}
			statuses[kind] = "identical"
		}
		if extra := len(planned.Requests) - len(captured.Requests); extra > 0 {
			t.Errorf("child %q: %d planned requests were not captured", captured.Argv, extra)
		}
	}
	return statuses
}

// TestCorpusRequests plans `loadwise check` for every corpus repo and compares the requests with Node's captures.
// Only payload.polyglot of the maint scan is normalized (set to null on both sides); packageRoot is the captured one.
func TestCorpusRequests(t *testing.T) {
	goldenRoot, corpusRoot := os.Getenv("LOADWISE_PLAN_GOLDEN_DIR"), os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if goldenRoot == "" || corpusRoot == "" {
		t.Skip("set LOADWISE_PLAN_GOLDEN_DIR and LOADWISE_PLAN_CORPUS_DIR to compare with the corpus captures")
	}
	repos, err := os.ReadDir(goldenRoot)
	if err != nil {
		t.Fatal(err)
	}
	report := []string{}
	for _, repo := range repos {
		for _, mode := range []string{"default", "all"} {
			folder := filepath.Join(goldenRoot, repo.Name(), mode, "requests")
			if _, err := os.Stat(folder); err != nil {
				continue
			}
			t.Run(repo.Name()+"/"+mode, func(t *testing.T) {
				statuses := compareRun(t, folder, emptyEnvironment)
				report = append(report, repo.Name()+"/"+mode+": markup="+statusOf(statuses, "markup")+
					" program="+statusOf(statuses, "program")+" maint="+statusOf(statuses, "maint"))
			})
		}
	}
	for _, line := range report {
		t.Log(line)
	}
}

func statusOf(statuses map[string]string, kind string) string {
	if status, ok := statuses[kind]; ok {
		return status
	}
	return "none"
}
