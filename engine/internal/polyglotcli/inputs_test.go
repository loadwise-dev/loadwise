package polyglotcli

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

const growingList = "def collect(values):\n    result = []\n    for item in values:\n        result = result + [item]\n" +
	"    return result\n"

// The growing-list rule is hidden until a config opts in.
const optIn = `{"showUnprovenRules": true}`

type report struct {
	ScannedFiles int             `json:"scannedFiles"`
	Skipped      json.RawMessage `json:"skippedFiles"`
	Findings     []struct {
		File   string `json:"file"`
		Line   int    `json:"line"`
		RuleID string `json:"ruleId"`
	} `json:"findings"`
}

func scanJSON(t *testing.T, directory string, args ...string) (report, Output) {
	t.Helper()
	output := execute(directory, Performance, append(args, "--json")...)
	var parsed report
	if err := json.Unmarshal([]byte(output.Stdout), &parsed); err != nil {
		t.Fatalf("%v: %d %s", err, output.Code, output.Stderr)
	}
	return parsed, output
}

func TestALargeFile(t *testing.T) {
	requireAstGrep(t)
	padding := strings.Repeat("value = 1\n", 200_000)
	directory := project(t, map[string]string{"large.py": padding + growingList, "loadwise.config.json": optIn})
	got, output := scanJSON(t, directory, "large.py")
	if output.Code != 1 || got.ScannedFiles != 1 || len(got.Findings) != 1 || got.Findings[0].Line != 200_004 {
		t.Errorf("%d %+v", output.Code, got)
	}
}

// A file over the retry limit keeps its parse error: a Go file ends the scan.
func TestAFileTooLargeToRetry(t *testing.T) {
	requireAstGrep(t)
	source := "package p\n\nfunc f() *string { return new(\"dev\") }\n" + strings.Repeat("// padding\n", 100_000)
	output := execute(project(t, map[string]string{"large.go": source}), Performance, "large.go", "--json")
	if output.Code != 2 || !strings.Contains(output.Stderr, "large.go:3:") {
		t.Errorf("%d %q %q", output.Code, output.Stdout, output.Stderr)
	}
}

// Enough long names for several parser processes, and enough exclusions to split a folder's globs.
func TestManyFiles(t *testing.T) {
	requireAstGrep(t)
	files := map[string]string{"loadwise.config.json": `{"showUnprovenRules": true, "ignore": ["src/excluded-*.py"]}`}
	var named []string
	for index := range 700 {
		name := fmt.Sprintf("src/a-rather-long-file-name-to-fill-the-command-%04d.py", index)
		files[name] = growingList
		named = append(named, name)
		files[fmt.Sprintf("src/excluded-%04d-with-a-long-name-to-fill-the-command-line.py", index)] = growingList
	}
	directory := project(t, files)
	for name, args := range map[string][]string{"explicit": named, "folder": {"."}} {
		got, output := scanJSON(t, directory, args...)
		if output.Code != 1 || got.ScannedFiles != len(named) || len(got.Findings) != len(named) ||
			got.Findings[0].File != named[0] || got.Findings[len(named)-1].File != named[len(named)-1] {
			t.Errorf("%s: %d, %d scanned, %d findings %s", name, output.Code, got.ScannedFiles, len(got.Findings),
				output.Stderr)
		}
	}
}

func TestExplicitDirectoryHonorsLaterIncludes(t *testing.T) {
	requireAstGrep(t)
	directory := project(t, map[string]string{
		"generated/keep.py":    growingList,
		"generated/broken.py":  "from (\n",
		"loadwise.config.json": `{"showUnprovenRules":true,"ignore":["generated",{"include":"generated/keep.py"}]}`,
	})
	for _, input := range []string{".", "generated"} {
		got, output := scanJSON(t, directory, input)
		if output.Code != 1 || got.ScannedFiles != 1 || len(got.Findings) != 1 || got.Findings[0].File != "generated/keep.py" {
			t.Errorf("%s: %+v %s", input, got, output.Stderr)
		}
	}
}

func TestSourcesThatAreNotUTF8(t *testing.T) {
	requireAstGrep(t)
	directory := project(t, map[string]string{"latin.py": "# caf\xe9\n" + growingList, "plain.py": growingList,
		"loadwise.config.json": optIn})
	for name, test := range map[string]struct {
		args    []string
		scanned int
	}{"explicit": {[]string{"latin.py"}, 0}, "folder": {[]string{"."}, 1}} {
		got, output := scanJSON(t, directory, test.args...)
		if output.Code != 2 || got.ScannedFiles != test.scanned || len(got.Findings) != test.scanned ||
			!strings.Contains(string(got.Skipped), `"reason": "skipped=invalidUtf8"`) {
			t.Errorf("%s: %d %+v %s", name, output.Code, got, got.Skipped)
		}
	}
}

// An ignored folder's parse error is not read; without the ignore list it ends the scan.
func TestIgnoreGlobsApplyBeforeParsing(t *testing.T) {
	requireAstGrep(t)
	files := map[string]string{"app.py": growingList, "generated/nested/unfinished.py": "from (\n",
		"ignore.json": `{"ignore": ["generated/**"]}`}
	directory := project(t, files)
	for _, pillar := range []string{Performance, Reliability, Security} {
		output := execute(directory, pillar, ".", "--loadwise-config", "ignore.json", "--json")
		if !strings.Contains(output.Stdout, `"scannedFiles": 1`) || output.Code == 2 {
			t.Errorf("%s: %d %s", pillar, output.Code, output.Stderr)
		}
	}
	if output := execute(directory, Performance, ".", "--json"); output.Code != 2 {
		t.Errorf("without the ignore list: %d %s", output.Code, output.Stderr)
	}
}
