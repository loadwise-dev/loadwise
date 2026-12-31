package polyglotcli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// findingFiles are the base names of the files the findings are in, sorted.
func findingFiles(outcome scanOutcome) []string {
	var names []string
	for _, finding := range outcome.Findings {
		names = append(names, filepath.Base(finding.File))
	}
	slices.Sort(names)
	return names
}

func TestIgnoredFilesAndFolders(t *testing.T) {
	requireAstGrep(t)

	t.Run("literal names and folders, without ignoring .gitignore entries named explicitly", func(t *testing.T) {
		directory := project(t, map[string]string{
			"generated[1].py": "def broken(:", "generated1.py": growingList, "local.py": growingList,
			"scratch.py": growingList, ".gitignore": "local.py\n", ".ignore": "scratch.py\n",
			"nested/generated[1].py": growingList, "generated {code,docs}/broken.py": "def broken(:",
		})
		if err := os.Mkdir(filepath.Join(directory, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		ignored := func(file string, _ bool) bool {
			return file == filepath.Join(directory, "generated[1].py") ||
				file == filepath.Join(directory, "generated {code,docs}")
		}
		walked := scanProject(directory, Performance, []string{"."}, ignored)
		if walked.Scanned != 2 || !slices.Equal(findingFiles(walked), []string{"generated1.py", "generated[1].py"}) {
			t.Errorf("%+v", walked)
		}
		named := scanProject(directory, Performance, []string{".", "local.py"}, ignored)
		if named.Scanned != 3 || !slices.Contains(findingFiles(named), "local.py") {
			t.Errorf("%+v", named)
		}
	})

	t.Run("everything ignored is an empty scan, a folder without sources an error", func(t *testing.T) {
		directory := project(t, map[string]string{"generated.py": "def broken(:", "notes/README.md": "No source code"})
		ignored := func(file string, _ bool) bool { return filepath.Base(file) == "generated.py" }
		if got := scanProject(directory, Performance, []string{"."}, ignored); got.Error != "" || got.Scanned != 0 ||
			len(got.Findings) != 0 || len(got.Skipped) != 0 {
			t.Errorf("%+v", got)
		}
		got := scanProject(directory, Performance, []string{"notes"}, ignored)
		if got.Error != "No supported source files were scanned." {
			t.Errorf("%+v", got)
		}
	})

	t.Run("more ignored files than one command line holds", func(t *testing.T) {
		const count = 600
		files := map[string]string{}
		name := func(index int) string {
			return fmt.Sprintf("long_service_module_number_%04d_handler_implementation_file.py", index)
		}
		for index := range count {
			files[name(index)] = fmt.Sprintf("def fn_%d():\n    return %d\n", index, index)
		}
		directory := project(t, files)
		first := scanProject(directory, Performance, []string{"."},
			func(file string, _ bool) bool { return filepath.Base(file) == name(0) })
		if first.Error != "" || first.Scanned != count-1 {
			t.Errorf("%+v", first)
		}
		write(t, filepath.Join(directory, ".ignore"), name(0)+"\n")
		write(t, filepath.Join(directory, name(0)), "def broken(:")
		kept := map[string]bool{}
		for index := 0; index < count; index += 20 {
			kept[name(index)] = true
		}
		filtered := scanProject(directory, Performance, []string{"."}, func(file string, subtree bool) bool {
			return !subtree && filepath.Ext(file) == ".py" && !kept[filepath.Base(file)]
		})
		if filtered.Error != "" || filtered.Scanned != len(kept)-1 || len(filtered.Skipped) != 0 {
			t.Errorf("%+v", filtered)
		}
	})

	t.Run("a named script type, ignored for reliability and not read for performance", func(t *testing.T) {
		directory := project(t, map[string]string{
			"alias.kts": "val x = 1\n", "example.kt": "fun main() {}\n", "shadow.go": "package demo\n",
		})
		got := scanProject(directory, Reliability, []string{"."},
			func(file string, _ bool) bool { return filepath.Base(file) == "alias.kts" })
		if got.Error != "" || got.Scanned != 2 {
			t.Errorf("%+v", got)
		}
		if got := scanProject(directory, Performance, []string{"alias.kts"}, nil); !strings.HasPrefix(got.Error,
			"Expected a directory or a .py, .go, .java, .cs, .rs, .php or .rb file: ") {
			t.Errorf("%+v", got)
		}
	})
}

type commandReport struct {
	ScannedFiles           int  `json:"scannedFiles"`
	ContextualFindingCount *int `json:"contextualFindingCount"`
	Findings               []struct {
		File   string `json:"file"`
		Line   int    `json:"line"`
		ID     string `json:"id"`
		RuleID string `json:"ruleId"`
		Level  string `json:"level"`
	} `json:"findings"`
}

func runJSON(t *testing.T, directory, pillar string, code int, args ...string) (commandReport, string) {
	t.Helper()
	output := execute(directory, pillar, append(args, "--json")...)
	var report commandReport
	if err := json.Unmarshal([]byte(output.Stdout), &report); err != nil || output.Code != code {
		t.Fatalf("code %d, want %d: %v\n%s\n%s", output.Code, code, err, output.Stdout, output.Stderr)
	}
	return report, output.Stdout
}

func TestRequestAdvisories(t *testing.T) {
	requireAstGrep(t)
	const requests = 24
	const rule = "python-requests-without-timeout"
	directory := project(t, map[string]string{
		"outbound.py":   "import requests\n" + strings.Repeat("requests.get(url); ", requests) + "\n",
		"suppressed.py": "import requests\nrequests.get(url)\n",
		"disabled.py":   "import requests\nrequests.get(url)\n",
		"policy.json":   `{"ignore": ["suppressed.py"], "overrides": [{"files": ["disabled.py"], "rules": {"` + rule + `": "off"}}]}`,
	})
	policy := filepath.Join(directory, "policy.json")
	args := []string{".", "outbound.py", "--loadwise-config", "policy.json"}
	listed := append(slices.Clone(args), "--include-contextual")
	onlyOutbound := func(report commandReport) bool {
		ids := map[string]bool{}
		for _, finding := range report.Findings {
			ids[finding.ID] = true
			if filepath.Base(finding.File) != "outbound.py" {
				return false
			}
		}
		return len(report.Findings) == requests && len(ids) == requests &&
			report.ContextualFindingCount != nil && *report.ContextualFindingCount == requests
	}

	report, _ := runJSON(t, directory, Reliability, 0, args...)
	if report.ScannedFiles != 2 || len(report.Findings) != 0 || report.ContextualFindingCount != nil {
		t.Errorf("by default: %+v", report)
	}
	// Listed contextual findings never count toward the exit code.
	if report, _ = runJSON(t, directory, Reliability, 0, listed...); report.ScannedFiles != 2 || !onlyOutbound(report) {
		t.Errorf("listed: %+v", report)
	}
	write(t, policy, `{"rules": {"`+rule+`": "off"}}`)
	report, _ = runJSON(t, directory, Reliability, 0, listed...)
	if report.ScannedFiles != 3 || len(report.Findings) != 0 || report.ContextualFindingCount != nil {
		t.Errorf("off: %+v", report)
	}
	write(t, policy, `{"rules": {"`+rule+`": "off"}, "overrides": [{"files": ["outbound.py"], "rules": {"`+rule+`": "warn"}}]}`)
	if report, _ = runJSON(t, directory, Reliability, 0, listed...); report.ScannedFiles != 3 || !onlyOutbound(report) {
		t.Errorf("enabled by override: %+v", report)
	}
}

// recordedProject is the project of the recorded scan that has both files.
func recordedProject(t *testing.T, first, second string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/scans.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []scanCase
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	for _, current := range cases {
		if _, found := current.Files[first]; !found {
			continue
		}
		if _, found := current.Files[second]; !found {
			continue
		}
		files := map[string]string{}
		for name, content := range current.Files {
			files[name] = content.Text
		}
		return project(t, files)
	}
	t.Fatalf("no recorded project has %s and %s", first, second)
	return ""
}

func TestJavaDesConfiguredLevels(t *testing.T) {
	requireAstGrep(t)
	directory := recordedProject(t, "CipherUse.java", "with-override.json")
	rules := func(report commandReport, file string) []string {
		var found []string
		for _, finding := range report.Findings {
			if filepath.Base(finding.File) == file {
				found = append(found, finding.RuleID+" "+finding.Level)
			}
		}
		slices.Sort(found)
		return found
	}
	off, _ := runJSON(t, directory, Security, 1, "CipherUse.java")
	if got := rules(off, "CipherUse.java"); !slices.Equal(got, []string{"java-runtime-exec "}) {
		t.Errorf("off: %q", got)
	}
	override, _ := runJSON(t, directory, Security, 0, "CipherUse.java", "--include-contextual",
		"--loadwise-config", "with-override.json")
	if got := rules(override, "CipherUse.java"); !slices.Equal(got, []string{"java-des-cipher warn", "java-runtime-exec "}) {
		t.Errorf("override: %q", got)
	}
	_, shown := runJSON(t, directory, Security, 1, "Plain.java", "--loadwise-config", "with-defaults.json")
	if !strings.Contains(shown, "The operation mode is not visible here") {
		t.Errorf("shown: %s", shown)
	}
	hidden, _ := runJSON(t, directory, Security, 0, "Plain.java", "--loadwise-config", "loadwise.config.json")
	if len(hidden.Findings) != 0 {
		t.Errorf("hidden: %+v", hidden)
	}
}

func TestLegacyDeserializationAnnotations(t *testing.T) {
	requireAstGrep(t)
	directory := recordedProject(t, "RequestHandler.cs", "rules.json")
	shown := execute(directory, Security, ".", "--format", "github", "--loadwise-config", "loadwise.config.json")
	annotated := false
	for _, line := range strings.Split(shown.Stdout, "\n") {
		if strings.HasPrefix(line, "::warning ") && strings.Contains(line, "csharp-binaryformatter-request-deserialization") &&
			strings.Contains(line, ".NET 9") {
			annotated = true
		}
	}
	if shown.Code != 1 || !annotated {
		t.Errorf("code %d\n%s\n%s", shown.Code, shown.Stdout, shown.Stderr)
	}
	off := execute(directory, Security, ".", "--format", "github", "--loadwise-config", "rules.json")
	if off.Code != 0 || strings.Contains(off.Stdout, "csharp-binaryformatter-request-deserialization") ||
		strings.Contains(off.Stdout, "java-objectinputstream-request-deserialization") {
		t.Errorf("code %d\n%s\n%s", off.Code, off.Stdout, off.Stderr)
	}
}
