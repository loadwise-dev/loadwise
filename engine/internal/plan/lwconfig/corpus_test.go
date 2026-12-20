package lwconfig

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// capture is one engine request the corpus harness recorded from a checker child of `loadwise check`.
type capture struct {
	Argv    []string `json:"argv"`
	Request *struct {
		SkipRules []string        `json:"skipRules"`
		Policy    json.RawMessage `json:"policy"`
		Scans     []struct {
			Kind    string `json:"kind"`
			Payload struct {
				Policy  json.RawMessage `json:"policy"`
				Options json.RawMessage `json:"options"`
			} `json:"payload"`
		} `json:"scans"`
	} `json:"request"`
}

// canonical writes a captured JSON value as JSON.stringify would, keeping its key order.
func canonical(t *testing.T, raw []byte) string {
	t.Helper()
	value, err := parseJSON(string(raw))
	if err != nil {
		t.Fatalf("invalid captured JSON: %v", err)
	}
	return jskit.JSONStringify(value)
}

func readCaptures(t *testing.T, folder string) (check []string, captures []capture) {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := entry.Name()
		isRequest := !strings.HasSuffix(name, "-process.json") && strings.Count(name, "-") == 1 &&
			strings.HasSuffix(name, ".json") && !strings.HasSuffix(name, "-exit.json") && !strings.HasSuffix(name, "-stopped.json")
		if !isRequest && !strings.HasSuffix(name, "-process.json") {
			continue
		}
		contents, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			t.Fatal(err)
		}
		var recorded capture
		if err := json.Unmarshal(contents, &recorded); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if strings.HasSuffix(name, "-process.json") {
			if len(recorded.Argv) > 0 && recorded.Argv[0] == "check" {
				check = recorded.Argv
			}
			continue
		}
		if recorded.Request != nil {
			captures = append(captures, recorded)
		}
	}
	return check, captures
}

// TestCorpusRequests compares what lwconfig derives for each corpus project with the requests Node sent the engine.
func TestCorpusRequests(t *testing.T) {
	goldenRoot, corpusRoot := os.Getenv("LOADWISE_PLAN_GOLDEN_DIR"), os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if goldenRoot == "" || corpusRoot == "" {
		t.Skip("set LOADWISE_PLAN_GOLDEN_DIR and LOADWISE_PLAN_CORPUS_DIR to compare with the corpus captures")
	}
	repos, err := os.ReadDir(goldenRoot)
	if err != nil {
		t.Fatal(err)
	}
	getenv := func(name string) string {
		if name == engineVariable {
			return "go"
		}
		return ""
	}
	for _, repo := range repos {
		for _, mode := range []string{"default", "all"} {
			folder := filepath.Join(goldenRoot, repo.Name(), mode, "requests")
			if _, err := os.Stat(folder); err != nil {
				continue
			}
			t.Run(repo.Name()+"/"+mode, func(t *testing.T) {
				check, captures := readCaptures(t, folder)
				if check == nil {
					t.Fatal("no check process captured")
				}
				directory := filepath.Join(corpusRoot, repo.Name())
				options, err := ParseCommandLine(check, directory, getenv)
				if err != nil {
					t.Fatalf("ParseCommandLine(%q): %v", check, err)
				}
				compareCaptures(t, options, directory, captures, getenv)
			})
		}
	}
}

func compareCaptures(t *testing.T, options *CheckOptions, directory string, captures []capture, getenv func(string) string) {
	t.Helper()
	sources := slices.DeleteFunc(slices.Clone(options.Selected), func(name string) bool { return name == "maint" })
	sharedArgv := append([]string{sources[0], "-p", ".", "--with", strings.Join(sources[1:], ",")},
		ChildFlags(options, sources[0], getenv)...)
	for _, other := range sources[1:] {
		for _, ruleID := range IgnoredRules(options, other) {
			sharedArgv = append(sharedArgv, optionArguments("--ignore", ruleID)...)
		}
	}
	maintArgv := append([]string{"maint", "."}, ChildFlags(options, "maint", getenv)...)
	compared := map[string]bool{}
	for _, recorded := range captures {
		request := recorded.Request
		switch {
		case slices.Equal(recorded.Argv, maintArgv):
			for _, scan := range request.Scans {
				if scan.Kind != "maint" {
					continue
				}
				policy, scanOptions, err := MaintPayload(MaintPayloadInput{Settings: options.Settings, Root: directory,
					Preview: len(options.Values.Ignore) == 0 && options.Baseline.WriteBaseline == nil})
				if err != nil {
					t.Fatal(err)
				}
				assertJSON(t, "maint policy", canonical(t, scan.Payload.Policy), jskit.JSONStringify(policy))
				assertJSON(t, "maint options", canonical(t, scan.Payload.Options), jskit.JSONStringify(scanOptions))
				compared["maint"] = true
			}
		case slices.Equal(recorded.Argv, sharedArgv):
			if request.Policy == nil {
				continue
			}
			want := SkipRules(options.Settings, options, getenv)
			if !slices.Equal(request.SkipRules, want) {
				t.Errorf("skipRules: captured %d rules, derived %d; first difference %s", len(request.SkipRules),
					len(want), firstDifference(request.SkipRules, want))
			}
			policy, err := SourcePolicy(SourcePolicyInputFor(options, sources, directory))
			if err != nil {
				t.Fatal(err)
			}
			assertJSON(t, "policy", canonical(t, request.Policy), jskit.JSONStringify(policy))
			compared["policy"] = true
		default:
			t.Errorf("unexpected child %q; derived shared %q and maint %q", recorded.Argv, sharedArgv, maintArgv)
		}
	}
	if !compared["maint"] || !compared["policy"] {
		t.Errorf("compared %v; a capture is missing", compared)
	}
}

func assertJSON(t *testing.T, label, captured, derived string) {
	t.Helper()
	if captured != derived {
		t.Errorf("%s differs:\ncaptured %s\nderived  %s", label, captured, derived)
	}
}

func firstDifference(left, right []string) string {
	for index := range max(len(left), len(right)) {
		var a, b string
		if index < len(left) {
			a = left[index]
		}
		if index < len(right) {
			b = right[index]
		}
		if a != b {
			return a + " / " + b
		}
	}
	return "none"
}
