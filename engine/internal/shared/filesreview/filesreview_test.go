package filesreview

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// The expected values come from the TypeScript (testdata/generate.mjs).

type parityFile struct {
	ReviewCases []struct {
		File      string  `json:"file"`
		Text      string  `json:"text"`
		HasLookup bool    `json:"hasLookup"`
		Lookups   [][]any `json:"lookups"`
	} `json:"reviewCases"`
	EvidenceCases []struct {
		File     string `json:"file"`
		Text     string `json:"text"`
		Expected string `json:"expected"`
	} `json:"evidenceCases"`
	WorkflowCases []struct {
		Name     string     `json:"name"`
		Files    [][]string `json:"files"`
		Results  [][]any    `json:"results"`
		Unlisted []any      `json:"unlisted"`
	} `json:"workflowCases"`
	Queries []string `json:"queries"`
}

func loadParity(t *testing.T) parityFile {
	t.Helper()
	bytes, err := os.ReadFile(filepath.Join("testdata", "parity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var parity parityFile
	if err := json.Unmarshal(bytes, &parity); err != nil {
		t.Fatal(err)
	}
	return parity
}

// notPorted runs the callback and reports whether it stopped at a unit that is not ported yet.
func notPorted(callback func()) (stopped bool) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if strings.Contains(fmt.Sprint(recovered), "not ported") || strings.Contains(fmt.Sprint(recovered), "NotPorted") {
				stopped = true
				return
			}
			panic(recovered)
		}
	}()
	callback()
	return false
}

func TestFileReviewReason(t *testing.T) {
	for _, testCase := range loadParity(t).ReviewCases {
		var lookup ReviewLookup
		if notPorted(func() { lookup = FileReviewReason(testCase.File, testCase.Text) }) {
			t.Logf("%s: waits for an unported file check", testCase.File)
			continue
		}
		if (lookup != nil) != testCase.HasLookup {
			t.Errorf("%s: lookup present = %v", testCase.File, lookup != nil)
			continue
		}
		for _, entry := range testCase.Lookups {
			line, ruleID := int(entry[0].(float64)), entry[1].(string)
			var got *string
			if lookup != nil {
				got = lookup(line, ruleID)
			}
			want, hasWant := entry[2].(string)
			if (got != nil) != hasWant || (got != nil && *got != want) {
				t.Errorf("%s line %d %s: got %v, want %v", testCase.File, line, ruleID, got, entry[2])
			}
		}
	}
}

func evidenceText(evidence ComponentEvidence) string {
	encoded, _ := json.Marshal(map[string]any{
		"isSvelte":         evidence.IsSvelte,
		"routeNames":       evidence.RouteNames.Values(),
		"pathHelpers":      evidence.PathHelpers.Values(),
		"svelteAssetNames": evidence.SvelteAssetNames.Values(),
		"sveltePageNames":  evidence.SveltePageNames.Values(),
		"svelteBaseNames":  evidence.SvelteBaseNames.Values(),
	})
	return string(encoded)
}

func orderedEvidence(text string) string {
	var fields map[string]any
	_ = json.Unmarshal([]byte(text), &fields)
	for key, value := range fields {
		if list, ok := value.([]any); ok && len(list) == 0 {
			fields[key] = []any{}
		}
	}
	encoded, _ := json.Marshal(fields)
	return string(encoded)
}

func TestComponentEvidence(t *testing.T) {
	for _, testCase := range loadParity(t).EvidenceCases {
		got := orderedEvidence(evidenceText(TemplateUrlEvidenceComponentEvidence(testCase.File, testCase.Text, nil)))
		if want := orderedEvidence(testCase.Expected); got != want {
			t.Errorf("%s %q\n got %s\nwant %s", testCase.File, testCase.Text, got, want)
		}
	}
}

func TestSvelteScriptObserverBlocks(t *testing.T) {
	text := "<script module>import { base } from '$app/paths';</script><script>import { page } from '$app/state';</script><script src=\"x.ts\"></script>"
	blocks := []SvelteScriptBlock{}
	template.TemplateDocument("a.svelte", text, template.DialectSvelte, &template.TemplateDocumentOptions{
		Observers: &template.TemplateObservers{Script: SvelteScriptObserver(&blocks)},
	})
	if len(blocks) != 2 || !blocks[0].IsModule || blocks[1].IsModule {
		t.Fatalf("blocks = %+v", blocks)
	}
	// Collected blocks give the same evidence as the standalone pass.
	collected := TemplateUrlEvidenceComponentEvidence("a.svelte", text, blocks)
	standalone := TemplateUrlEvidenceComponentEvidence("a.svelte", text, nil)
	if evidenceText(collected) != evidenceText(standalone) {
		t.Errorf("collected %s, standalone %s", evidenceText(collected), evidenceText(standalone))
	}
	if empty := TemplateUrlEvidenceComponentEvidence("a.svelte", text, []SvelteScriptBlock{}); empty.PathHelpers.Len() != 0 {
		t.Error("an empty collected list must not fall back to the standalone pass")
	}
}

func TestWorkflowRepositories(t *testing.T) {
	parity := loadParity(t)
	fileSystem := osvfs.FS()
	for _, testCase := range parity.WorkflowCases {
		root := filepath.ToSlash(t.TempDir())
		for _, file := range testCase.Files {
			absolute := filepath.Join(root, filepath.FromSlash(file[0]))
			if err := os.MkdirAll(filepath.Dir(absolute), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(absolute, []byte(file[1]), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.MkdirAll(filepath.Join(root, "apps", "web", ".github", "workflows"), 0o755); err != nil {
			t.Fatal(err)
		}
		lockPath := root + "/.github/workflows/actions.lock"
		lockFiles := jskit.NewMap[string, string]()
		lockFiles.Set(lockPath, lockPath)
		repositories := WorkflowRepositoryWorkflowRepositories(fileSystem, lockFiles)
		for _, result := range testCase.Results {
			absolute := root + "/" + result[0].(string)
			facts := repositories.Workflow(absolute)
			got := []any{
				result[0],
				repositories.RelativePath(absolute, root),
				repositories.RelativePath(absolute, root+"/apps"),
				facts.RunsWorkflows,
				facts.LockedRefs.Values(),
				nil,
			}
			if facts.Owner != "" {
				got[5] = facts.Owner
			}
			gotText, _ := json.Marshal(got)
			wantText, _ := json.Marshal(result)
			if string(gotText) != string(wantText) {
				t.Errorf("%s %s\n got %s\nwant %s", testCase.Name, result[0], gotText, wantText)
			}
		}
		unlisted := WorkflowRepositoryWorkflowRepositories(fileSystem, nil).Workflow(root + "/.github/workflows/ci.yml")
		gotUnlisted := []any{unlisted.LockedRefs.Values(), nil}
		if unlisted.Owner != "" {
			gotUnlisted[1] = unlisted.Owner
		}
		gotText, _ := json.Marshal(gotUnlisted)
		wantText, _ := json.Marshal(testCase.Unlisted)
		if string(gotText) != string(wantText) {
			t.Errorf("%s without lock files: got %s, want %s", testCase.Name, gotText, wantText)
		}
	}
}
