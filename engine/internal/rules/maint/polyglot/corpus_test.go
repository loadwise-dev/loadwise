package polyglot

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// TestCorpusMatchesJavaScript compares Analyze with analyzePolyglot's captured output. LOADWISE_POLYGLOT_CORPUS names
// a folder of <repo>.json captures ({files, analysis, stderr}) and LOADWISE_POLYGLOT_REPOS the folder holding each
// repo; LOADWISE_PACKAGE_ROOT is the Loadwise package.
func TestCorpusMatchesJavaScript(t *testing.T) {
	captures, repos := os.Getenv("LOADWISE_POLYGLOT_CORPUS"), os.Getenv("LOADWISE_POLYGLOT_REPOS")
	if captures == "" || repos == "" {
		t.Skip("set LOADWISE_POLYGLOT_CORPUS and LOADWISE_POLYGLOT_REPOS to compare with captured JavaScript output")
	}
	packageRoot := os.Getenv("LOADWISE_PACKAGE_ROOT")
	entries, err := os.ReadDir(captures)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		name := strings.TrimSuffix(entry.Name(), ".json")
		t.Run(name, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join(captures, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			var capture struct {
				Files    []string        `json:"files"`
				Analysis json.RawMessage `json:"analysis"`
				Stderr   string          `json:"stderr"`
			}
			if err := json.Unmarshal(data, &capture); err != nil {
				t.Fatal(err)
			}
			started := time.Now()
			result, err := Analyze(Request{Root: filepath.Join(repos, name), Files: capture.Files, PackageRoot: packageRoot})
			if err != nil {
				t.Fatal(err)
			}
			if result.Unsupported != "" {
				t.Logf("unsupported: %s", result.Unsupported)
				return
			}
			var want, got any
			_ = json.Unmarshal(capture.Analysis, &want)
			if err := json.Unmarshal(result.Analysis, &got); err != nil {
				t.Fatalf("invalid analysis: %v", err)
			}
			if !reflect.DeepEqual(want, got) {
				t.Errorf("analysis differs:\nwant %s\n got %s", capture.Analysis, result.Analysis)
			}
			stderr := ""
			for _, note := range result.Notes {
				stderr += note + "\n"
			}
			if stderr != capture.Stderr {
				t.Errorf("stderr differs: want %q, got %q", capture.Stderr, stderr)
			}
			t.Logf("%d files in %v", len(capture.Files), time.Since(started))
		})
	}
}
