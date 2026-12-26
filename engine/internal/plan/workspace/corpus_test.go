package workspace

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
)

type capturedRequest struct {
	Argv    []string `json:"argv"`
	Request struct {
		Jobs []struct {
			Config            *string      `json:"config"`
			WorkspacePackages *[][2]string `json:"workspacePackages"`
		} `json:"jobs"`
		Scans []struct {
			Kind    string          `json:"kind"`
			Payload json.RawMessage `json:"payload"`
		} `json:"scans"`
	} `json:"request"`
}

type capturedRun struct {
	children []string
	markup   *MarkupPayload
	programs []string
}

var requestFile = regexp.MustCompile(`^(\d+)-(\d{3})\.json$`)

func readJSONFile(t *testing.T, filename string, value any) {
	t.Helper()
	data, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, value); err != nil {
		t.Fatalf("%s: %v", filename, err)
	}
}

func programLine(config string, packages *[][2]string) string {
	if config == "" {
		config = "<sweep>"
	}
	if packages == nil {
		return config + " wp=<none>"
	}
	encoded, _ := json.Marshal(*packages)
	return config + " wp=" + string(encoded)
}

// loadCapture reads one captured `loadwise check` run: the child argv, the source child's first markup payload and
// the distinct configs of its first program request.
func loadCapture(t *testing.T, directory string) capturedRun {
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Fatal(err)
	}
	argvByPID := map[string][]string{}
	requestsByPID := map[string][]string{}
	for _, entry := range entries {
		name := entry.Name()
		if pid, found := strings.CutSuffix(name, "-process.json"); found {
			var process struct {
				Argv []string `json:"argv"`
			}
			readJSONFile(t, filepath.Join(directory, name), &process)
			argvByPID[pid] = process.Argv
		} else if match := requestFile.FindStringSubmatch(name); match != nil {
			requestsByPID[match[1]] = append(requestsByPID[match[1]], name)
		}
	}
	run := capturedRun{}
	for pid, argv := range argvByPID {
		var requests []capturedRequest
		sort.Strings(requestsByPID[pid])
		for _, name := range requestsByPID[pid] {
			var request capturedRequest
			readJSONFile(t, filepath.Join(directory, name), &request)
			requests = append(requests, request)
		}
		if len(argv) == 0 && len(requests) > 0 {
			argv = requests[0].Argv
		}
		if len(argv) == 0 || argv[0] == "check" {
			continue
		}
		run.children = append(run.children, strings.Join(argv, " "))
		if !slices.Contains(argv, "--with") && argv[0] != "perf" {
			continue
		}
		for _, request := range requests {
			if run.markup == nil && len(request.Request.Scans) > 0 && request.Request.Scans[0].Kind == "markup" {
				run.markup = &MarkupPayload{}
				if err := json.Unmarshal(request.Request.Scans[0].Payload, run.markup); err != nil {
					t.Fatal(err)
				}
			}
			if run.programs == nil && len(request.Request.Jobs) > 0 {
				run.programs = []string{}
				last := "\x00"
				for _, job := range request.Request.Jobs {
					config := ""
					if job.Config != nil {
						config = *job.Config
					}
					if config == last {
						continue
					}
					last = config
					run.programs = append(run.programs, programLine(config, job.WorkspacePackages))
				}
			}
		}
	}
	sort.Strings(run.children)
	return run
}

func plannedRun(target *Target) capturedRun {
	run := capturedRun{}
	for _, child := range target.Children {
		if len(child.Argv) > 0 {
			run.children = append(run.children, strings.Join(child.Argv, " "))
		}
	}
	sort.Strings(run.children)
	if target.Source == nil {
		return run
	}
	run.markup = target.Source.Markup
	for _, program := range target.Source.Programs {
		if program.Request != 0 {
			continue
		}
		if run.programs == nil {
			run.programs = []string{}
		}
		var packages *[][2]string
		if program.WorkspacePackages != nil {
			packages = &program.WorkspacePackages
		}
		line := programLine(program.Config, packages)
		if len(run.programs) == 0 || run.programs[len(run.programs)-1] != line {
			run.programs = append(run.programs, line)
		}
	}
	return run
}

func describeDifference(label string, want []string, got []string) string {
	var builder strings.Builder
	fmt.Fprintf(&builder, "%s differ (want %d, got %d)", label, len(want), len(got))
	for index := 0; index < max(len(want), len(got)); index++ {
		left, right := "", ""
		if index < len(want) {
			left = want[index]
		}
		if index < len(got) {
			right = got[index]
		}
		if left != right {
			fmt.Fprintf(&builder, "\n  [%d] want %.300s\n      got  %.300s", index, left, right)
		}
	}
	return builder.String()
}

// TestCorpusGoldens compares the plan with `loadwise check` runs captured on the corpus.
func TestCorpusGoldens(t *testing.T) {
	goldenDirectory, corpusDirectory := os.Getenv("LOADWISE_PLAN_GOLDEN_DIR"), os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if goldenDirectory == "" || corpusDirectory == "" {
		t.Skip("set LOADWISE_PLAN_GOLDEN_DIR and LOADWISE_PLAN_CORPUS_DIR")
	}
	repositories, err := os.ReadDir(goldenDirectory)
	if err != nil {
		t.Fatal(err)
	}
	for _, repository := range repositories {
		for _, mode := range []string{"default", "all"} {
			requests := filepath.Join(goldenDirectory, repository.Name(), mode, "requests")
			if _, err := os.Stat(requests); err != nil {
				continue
			}
			t.Run(repository.Name()+"/"+mode, func(t *testing.T) {
				want := loadCapture(t, requests)
				root := filepath.Join(corpusDirectory, repository.Name())
				options := Options{
					Lister: newSystemLister(root),
					Flags:  CheckFlags{IncludeContextual: mode == "all", SkipHiddenRules: mode == "default"},
				}
				started := time.Now()
				target, err := Discover(root, options)
				elapsed := time.Since(started)
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("discovery took %v", elapsed.Round(time.Millisecond))
				got := plannedRun(target)
				if !reflect.DeepEqual(want.children, got.children) {
					t.Errorf("%s", describeDifference("child argv", want.children, got.children))
				}
				if !reflect.DeepEqual(want.markup, got.markup) {
					var wantFiles, gotFiles []string
					if want.markup != nil {
						wantFiles = want.markup.Files
					}
					if got.markup != nil {
						gotFiles = got.markup.Files
					}
					t.Errorf("%s", describeDifference("markup files", wantFiles, gotFiles))
				}
				if !reflect.DeepEqual(want.programs, got.programs) {
					t.Errorf("%s", describeDifference("program configs", want.programs, got.programs))
				}
			})
		}
	}
}
