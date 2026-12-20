package filesindex

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesinjection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// goldenRoot holds the exported JavaScript goldens (see fixture-export/README.md). The test skips without them.
const defaultGoldenRoot = "C:/Users/Zstations/Desktop/AI Output/loadwise-speed-experiments/go-port-research/fixture-export/goldens/sec"

type directGolden struct {
	Entry  string `json:"entry"`
	Policy struct {
		FileArgument   *string `json:"fileArgument"`
		LockfileBeside *bool   `json:"lockfileBeside"`
		SamplePath     *string `json:"samplePath"`
	} `json:"policy"`
	Target   string            `json:"target"`
	Files    map[string]string `json:"files"`
	Expected json.RawMessage   `json:"expected"`
}

func normalizeJSON(raw []byte) string {
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil {
		return string(raw)
	}
	return compact.String()
}

// findingsJSON encodes without HTML escaping, as JSON.stringify writes the goldens.
func findingsJSON(findings []model.FileFinding) string {
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(findings); err != nil {
		return err.Error()
	}
	return normalizeJSON(encoded.Bytes())
}

// runDirectGoldens replays every golden of one entry through run and returns the failures.
func runDirectGoldens(t *testing.T, entry string, run func(golden directGolden, text string) []model.FileFinding) {
	root := os.Getenv("LOADWISE_GOLDENS")
	if root == "" {
		root = defaultGoldenRoot
	}
	paths, _ := filepath.Glob(filepath.Join(root, "*", "*.json"))
	if len(paths) == 0 {
		t.Skip("goldens not available")
	}
	total, failed := 0, 0
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var golden directGolden
		if json.Unmarshal(raw, &golden) != nil || golden.Entry != entry {
			continue
		}
		if maxText, parseError := strconv.Atoi(os.Getenv("LOADWISE_GOLDEN_MAX_TEXT")); parseError == nil && len(golden.Files[golden.Target]) > maxText*1000 {
			t.Logf("skipped %s: %d bytes", path, len(golden.Files[golden.Target]))
			continue
		}
		total++
		actual := func() (result string) {
			defer func() {
				if thrown := recover(); thrown != nil {
					result = fmt.Sprint("panic: ", thrown)
				}
			}()
			return findingsJSON(run(golden, golden.Files[golden.Target]))
		}()
		if expected := normalizeJSON(golden.Expected); actual != expected {
			failed++
			if failed <= 5 {
				t.Errorf("%s\n expected %s\n actual   %s", path, expected, actual)
			}
		}
	}
	t.Logf("%s: %d goldens, %d failed", entry, total, failed)
	if failed > 0 {
		t.Fail()
	}
}

func TestJenkinsfileGoldens(t *testing.T) {
	runDirectGoldens(t, "checkJenkinsfile", func(golden directGolden, text string) []model.FileFinding {
		return CheckJenkinsfile(text)
	})
}

func TestHostingConfigGoldens(t *testing.T) {
	runDirectGoldens(t, "checkHostingConfig", func(golden directGolden, text string) []model.FileFinding {
		return CheckHostingConfig(*golden.Policy.FileArgument, text)
	})
}

func TestDockerfileGoldens(t *testing.T) {
	runDirectGoldens(t, "checkDockerfile", func(golden directGolden, text string) []model.FileFinding {
		return CheckDockerfile(nil, *golden.Policy.FileArgument, text, golden.Policy.LockfileBeside)
	})
}

func TestSecretsGoldens(t *testing.T) {
	runDirectGoldens(t, "checkSecrets", func(golden directGolden, text string) []model.FileFinding {
		return CheckSecrets(*golden.Policy.FileArgument, text, golden.Policy.SamplePath)
	})
}

func TestComponentMarkupGoldens(t *testing.T) {
	runDirectGoldens(t, "checkComponentMarkup", func(golden directGolden, text string) []model.FileFinding {
		return CheckComponentMarkup(golden.Target, text).Findings
	})
}

func TestTerraformGoldens(t *testing.T) {
	runDirectGoldens(t, "checkTerraform", func(golden directGolden, text string) []model.FileFinding {
		return filesinjection.CheckTerraform(text)
	})
}

type mutatedCase struct {
	ID             string          `json:"id"`
	Entry          string          `json:"entry"`
	File           *string         `json:"file"`
	LockfileBeside *bool           `json:"lockfileBeside"`
	SamplePath     *string         `json:"samplePath"`
	Text           string          `json:"text"`
	Expected       json.RawMessage `json:"expected"`
}

// TestMutatedInputsMatchJavaScript replays inputs derived from the goldens (CRLF, non-ASCII text, line separators)
// that Node computed with the TypeScript modules. LOADWISE_MUTATED_CASES names the file of cases.
func TestMutatedInputsMatchJavaScript(t *testing.T) {
	path := os.Getenv("LOADWISE_MUTATED_CASES")
	if path == "" {
		t.Skip("LOADWISE_MUTATED_CASES is not set")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Skip(err)
	}
	var cases []mutatedCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, testCase := range cases {
		if bytes.HasPrefix(testCase.Expected, []byte(`{"thrown"`)) {
			continue
		}
		actual := func() (result string) {
			defer func() {
				if thrown := recover(); thrown != nil {
					result = fmt.Sprint("panic: ", thrown)
				}
			}()
			var findings []model.FileFinding
			switch testCase.Entry {
			case "checkDockerfile":
				findings = CheckDockerfile(nil, *testCase.File, testCase.Text, testCase.LockfileBeside)
			case "checkSecrets":
				findings = CheckSecrets(*testCase.File, testCase.Text, testCase.SamplePath)
			case "checkHostingConfig":
				findings = CheckHostingConfig(*testCase.File, testCase.Text)
			case "checkJenkinsfile":
				findings = CheckJenkinsfile(testCase.Text)
			case "checkTerraform":
				findings = filesinjection.CheckTerraform(testCase.Text)
			}
			return findingsJSON(findings)
		}()
		if expected := normalizeJSON(testCase.Expected); actual != expected {
			failed++
			if failed <= 5 {
				t.Errorf("%s\n expected %s\n actual   %s", testCase.ID, expected, actual)
			}
		}
	}
	t.Logf("%d cases, %d failed", len(cases), failed)
}
