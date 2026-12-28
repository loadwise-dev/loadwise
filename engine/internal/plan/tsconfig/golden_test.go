package tsconfig

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// goldenConfig is one config a corpus dump recorded from parseProjectConfig in Node.
type goldenConfig struct {
	Config            string          `json:"config"`
	Options           string          `json:"options"`
	FileNames         []string        `json:"fileNames"`
	ProjectReferences json.RawMessage `json:"projectReferences"`
	Errors            []struct {
		Code     int     `json:"code"`
		Category int     `json:"category"`
		Text     string  `json:"text"`
		File     *string `json:"file"`
		Start    *int    `json:"start"`
		Length   *int    `json:"length"`
	} `json:"errors"`
	Throws *string `json:"throws"`
}

// TestCorpusGolden compares every config of every corpus repo with the Node dumps, and the settings of every
// captured program job with PlannedSettings. LOADWISE_PLAN_TSCONFIG_GOLDEN names the dump folder,
// LOADWISE_PLAN_CORPUS_DIR the corpus and LOADWISE_PLAN_GOLDEN_DIR, optionally, the captured requests.
func TestCorpusGolden(t *testing.T) {
	dumps := os.Getenv("LOADWISE_PLAN_TSCONFIG_GOLDEN")
	corpus := os.Getenv("LOADWISE_PLAN_CORPUS_DIR")
	if dumps == "" || corpus == "" {
		t.Skip("set LOADWISE_PLAN_TSCONFIG_GOLDEN and LOADWISE_PLAN_CORPUS_DIR")
	}
	requests := os.Getenv("LOADWISE_PLAN_GOLDEN_DIR")
	entries, err := os.ReadDir(dumps)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		repo := strings.TrimSuffix(entry.Name(), ".json")
		t.Run(repo, func(t *testing.T) {
			var dump struct {
				Configs []goldenConfig `json:"configs"`
			}
			readJSON(t, filepath.Join(dumps, entry.Name()), &dump)
			root := filepath.Join(corpus, repo)
			host := OSHost(root)
			started := time.Now()
			parsedByConfig := map[string]*Parsed{}
			identical := 0
			for _, golden := range dump.Configs {
				config := filepath.Join(root, filepath.FromSlash(golden.Config))
				parsed, err := Parse(config, host)
				parsedByConfig[strings.ToLower(config)] = parsed
				if diff := compareGolden(golden, parsed, err); diff != "" {
					t.Errorf("%s: %s", golden.Config, diff)
					continue
				}
				identical++
			}
			t.Logf("configs identical %d/%d in %v", identical, len(dump.Configs), time.Since(started))
			if requests != "" {
				compareJobSettings(t, filepath.Join(requests, repo, "default", "requests"), host, parsedByConfig)
			}
		})
	}
}

func compareGolden(golden goldenConfig, parsed *Parsed, err error) string {
	if golden.Throws != nil {
		if err == nil || err.Error() != *golden.Throws {
			return "throws " + *golden.Throws + ", got " + errorText(err)
		}
		return ""
	}
	if err != nil {
		return "unexpected error " + err.Error()
	}
	if options := Stringify(parsed.Options); options != golden.Options {
		return "options\n  want " + golden.Options + "\n  got  " + options
	}
	if !slices.Equal(parsed.FileNames, golden.FileNames) && !(len(parsed.FileNames) == 0 && len(golden.FileNames) == 0) {
		return "fileNames " + firstDifference(golden.FileNames, parsed.FileNames)
	}
	wantReferences := compactJSON(golden.ProjectReferences)
	gotReferences := "null"
	if parsed.ProjectReferences != nil {
		encoded, _ := json.Marshal(parsed.ProjectReferences)
		gotReferences = string(encoded)
	}
	if wantReferences != gotReferences {
		return "projectReferences\n  want " + wantReferences + "\n  got  " + gotReferences
	}
	var want, got []string
	for _, diagnostic := range golden.Errors {
		file, start, length := "", -1, -1
		if diagnostic.File != nil {
			file = *diagnostic.File
		}
		if diagnostic.Start != nil {
			start = *diagnostic.Start
		}
		if diagnostic.Length != nil {
			length = *diagnostic.Length
		}
		want = append(want, diagnosticKey(diagnostic.Code, diagnostic.Category, diagnostic.Text, file, start, length))
	}
	for _, diagnostic := range parsed.Errors {
		got = append(got, diagnosticKey(diagnostic.Code, diagnostic.Category, diagnostic.Text, diagnostic.File, diagnostic.Start, diagnostic.Length))
	}
	if !slices.Equal(want, got) {
		return "errors\n  want " + strings.Join(want, "\n       ") + "\n  got  " + strings.Join(got, "\n       ")
	}
	return ""
}

func diagnosticKey(code, category int, text, file string, start, length int) string {
	encoded, _ := json.Marshal([]any{code, category, text, file, start, length})
	return string(encoded)
}

func errorText(err error) string {
	if err == nil {
		return "no error"
	}
	return err.Error()
}

func firstDifference(want, got []string) string {
	for index := 0; index < len(want) || index < len(got); index++ {
		var wantItem, gotItem string
		if index < len(want) {
			wantItem = want[index]
		}
		if index < len(got) {
			gotItem = got[index]
		}
		if wantItem != gotItem {
			return "differ at " + itoa(index) + " (want " + itoa(len(want)) + ", got " + itoa(len(got)) + "): want " + wantItem + ", got " + gotItem
		}
	}
	return ""
}

func itoa(value int) string {
	return jsNumber(float64(value))
}

func compactJSON(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "null"
	}
	var buffer bytes.Buffer
	if err := json.Compact(&buffer, raw); err != nil {
		return string(raw)
	}
	return buffer.String()
}

func readJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, value); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
}

// compareJobSettings checks the settings of every captured program job that names a config.
func compareJobSettings(t *testing.T, directory string, host Host, parsedByConfig map[string]*Parsed) {
	t.Helper()
	entries, err := os.ReadDir(directory)
	if err != nil {
		t.Logf("no captured requests: %v", err)
		return
	}
	total, identical := 0, 0
	for _, entry := range entries {
		name := entry.Name()
		if !strings.HasSuffix(name, ".json") || !strings.Contains(name, "-0") {
			continue
		}
		var capture struct {
			Request struct {
				Jobs []struct {
					Config   string          `json:"config"`
					Settings json.RawMessage `json:"settings"`
				} `json:"jobs"`
			} `json:"request"`
		}
		readJSON(t, filepath.Join(directory, name), &capture)
		for _, job := range capture.Request.Jobs {
			if job.Config == "" {
				continue
			}
			total++
			parsed, ok := parsedByConfig[strings.ToLower(job.Config)]
			if !ok {
				parsed, err = Parse(job.Config, host)
				if err != nil {
					t.Errorf("job %s: %v", job.Config, err)
					continue
				}
				parsedByConfig[strings.ToLower(job.Config)] = parsed
			}
			want := compactJSON(job.Settings)
			got := Stringify(PlannedSettings(parsed, HasMissingPackageBase(parsed.Errors)))
			if want != got {
				t.Errorf("job settings %s\n  want %s\n  got  %s", job.Config, want, got)
				continue
			}
			identical++
		}
	}
	t.Logf("job settings identical %d/%d", identical, total)
}
