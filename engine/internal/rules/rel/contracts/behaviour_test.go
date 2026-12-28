package contracts

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// The messages, positions and outcomes below are those the TypeScript reader and `rel contracts` gave the same inputs
// (test/performance/contracts-yaml, contracts-snapshots and contracts-git-files).

func repeatedLines(count int, line func(index int) string) string {
	lines := make([]string, count)
	for index := range lines {
		lines[index] = line(index)
	}
	return strings.Join(lines, "\n")
}

func sharedAnchor(properties int, uses int) string {
	return "shared: &shared\n" +
		repeatedLines(properties, func(index int) string { return fmt.Sprintf("    field%d: {type: string}", index) }) +
		"\n" + repeatedLines(uses, func(index int) string { return fmt.Sprintf("use%d: *shared", index) }) + "\n"
}

func exponentialAliases() string {
	levels := []string{"l0: &l0 [0, 0, 0, 0, 0, 0, 0, 0, 0, 0]"}
	for level := 1; level <= 7; level++ {
		aliases := strings.Repeat(fmt.Sprintf("*l%d, ", level-1), 9) + fmt.Sprintf("*l%d", level-1)
		levels = append(levels, fmt.Sprintf("l%d: &l%d [%s]", level, level, aliases))
	}
	return strings.Join(levels, "\n") + "\n"
}

func TestYAMLAliasLimits(t *testing.T) {
	const aliasCount, anchorCount = 20_000, 10_001
	nested := "failure: &failure {description: error}\nerrors: &errors {\"500\": *failure}\ndirect:\n" +
		repeatedLines(120, func(index int) string { return fmt.Sprintf("  f%d: *failure", index) }) + "\nnested:\n" +
		repeatedLines(120, func(index int) string { return fmt.Sprintf("  e%d: *errors", index) }) + "\n"
	documents := []struct {
		name, text, refusal string
	}{
		{"recursive mapping", "item: &item { child: *item }", "Recursive YAML alias. Compare a JSON export instead."},
		{"recursive after an earlier anchor", "old: &item {}\nitems: &item [*item]", "Recursive YAML alias. Compare a JSON export instead."},
		{"millions of nodes", sharedAnchor(1000, 2500), "YAML aliases expand to 10009003 nodes, over the 2000000 node limit. Compare a JSON export instead."},
		{"modest anchor reused", sharedAnchor(10, 2000), ""},
		{"nested small anchors", nested, ""},
		{"exponential", exponentialAliases(), "YAML aliases expand to 123456797 nodes, over the 2000000 node limit. Compare a JSON export instead."},
		{"one anchor on thousands of operations", "x-shared:\n  failure: &failure {description: error}\npaths:\n" +
			repeatedLines(3000, func(index int) string { return fmt.Sprintf("  /items%d:\n    \"500\": *failure", index) }) + "\n", ""},
		{"too many aliases", "shared: &shared {a: 1}\n" + repeatedLines(20_001, func(index int) string { return fmt.Sprintf("use%d: *shared", index) }) + "\n",
			"YAML document uses 20001 aliases, over the 20000 alias limit. Compare a JSON export instead."},
		{"anchors times aliases", "anchors:\n" + repeatedLines(anchorCount, func(index int) string { return fmt.Sprintf("  - &a%d %d", index, index) }) +
			"\naliases:\n" + repeatedLines(aliasCount, func(index int) string { return fmt.Sprintf("  - *a%d", index%anchorCount) }) + "\n",
			"YAML document has 10001 anchors and 20000 aliases, over the 200000000 anchor-times-alias limit. Compare a JSON export instead."},
	}
	for _, document := range documents {
		t.Run(document.name, func(t *testing.T) {
			_, err := parseYAML(document.text)
			refusal := ""
			if err != nil {
				refusal = err.Error()
			}
			if refusal != document.refusal {
				t.Errorf("refusal %q, want %q", refusal, document.refusal)
			}
		})
	}
}

func TestYAMLLocatesThroughAnAlias(t *testing.T) {
	source, err := parseYAML("shared: &shared\n  inner:\n    leaf: 1\nuse: *shared\n")
	if err != nil {
		t.Fatal(err)
	}
	if found := source.locator([]string{"use", "inner", "leaf"}); found != (position{line: 3, column: 5}) {
		t.Errorf("located %+v", found)
	}
}

func gitIn(t *testing.T, directory string, args ...string) string {
	t.Helper()
	command := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "gc.auto=0"}, args...)...)
	command.Dir = directory
	output, err := command.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(output))
}

const removedOperationBase = `{"openapi":"3.1.0","paths":{"/orders":{"get":{"responses":{"200":{"description":"ok"}}}}}}`

func checkedReport(t *testing.T, directory string) *Report {
	t.Helper()
	report, err := Check(directory, "HEAD", everyFile)
	if err != nil {
		t.Fatal(err)
	}
	return report
}

func TestBaseEntryWithAnUnavailableBlobIsIncomplete(t *testing.T) {
	directory := committedProject(t, map[string]string{"openapi.json": removedOperationBase, "shared.json": "{}"})
	writeFiles(t, directory, map[string]string{"shared.json": `{ "type": "integer" }`})
	object := gitIn(t, directory, "rev-parse", "HEAD:openapi.json")
	if err := os.Remove(filepath.Join(directory, ".git", "objects", object[:2], object[2:])); err != nil {
		t.Fatal(err)
	}
	if report := checkedReport(t, directory); !report.Incomplete || len(report.Findings) != 0 {
		t.Errorf("incomplete %v, findings %v", report.Incomplete, report.Findings)
	}
}

func TestContractLeftOnDiskAfterLeavingTheIndexIsCompared(t *testing.T) {
	directory := committedProject(t, map[string]string{"openapi.json": removedOperationBase})
	gitIn(t, directory, "rm", "-q", "--cached", "openapi.json")
	writeFiles(t, directory, map[string]string{"openapi.json": `{"openapi":"3.1.0","paths":{}}`})
	findings := reported(t, checkedReport(t, directory))
	if len(findings) != 1 || findings[0].RuleID != "api-removed-operation" {
		t.Errorf("findings %+v", findings)
	}
}

// recordAsSymlink stages file as a symbolic link to target, which works without creating a real link.
func recordAsSymlink(t *testing.T, directory string, file string) {
	t.Helper()
	blob := gitIn(t, directory, "hash-object", "-w", file)
	gitIn(t, directory, "update-index", "--add", "--cacheinfo", "120000,"+blob+","+file)
}

const linkedOperationBase = `{"openapi":"3.1.0","paths":{"/orders":{"$ref":"order-link.json"}}}`

func checkSymlinkRefused(t *testing.T, directory string) {
	t.Helper()
	report := checkedReport(t, directory)
	stderr := strings.Join(report.Stderr, "\n")
	if !report.Incomplete || !strings.Contains(stderr, "symbolic links are unsupported") || !strings.Contains(stderr, "order-link.json") {
		t.Errorf("incomplete %v, stderr %q", report.Incomplete, report.Stderr)
	}
}

func TestReferencedSymlinkInTheBaseTreeIsRefused(t *testing.T) {
	operation := `{"get":{"responses":{"200":{"description":"ok"}}}}`
	directory := committedProject(t, map[string]string{"openapi.json": linkedOperationBase, "order-link.json": "target.json", "target.json": operation})
	recordAsSymlink(t, directory, "order-link.json")
	gitIn(t, directory, "commit", "-qm", "link")
	writeFiles(t, directory, map[string]string{"order-link.json": operation})
	checkSymlinkRefused(t, directory)
}

func TestReferencedSymlinkInTheWorkingTreeIsRefused(t *testing.T) {
	operation := `{"get":{"responses":{"200":{"description":"ok"}}}}`
	directory := committedProject(t, map[string]string{"openapi.json": linkedOperationBase, "order-link.json": operation, "target.json": operation})
	link := filepath.Join(directory, "order-link.json")
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("target.json", link); err != nil {
		t.Skip("creating file symlinks needs Developer Mode or elevated rights on Windows: ", err)
	}
	checkSymlinkRefused(t, directory)
}

func TestProjectFilesLeaveOutRecordedSymlinks(t *testing.T) {
	directory := committedProject(t, map[string]string{"regular.ts": "export {};\n"})
	writeFiles(t, directory, map[string]string{"link.ts": "regular.ts"})
	recordAsSymlink(t, directory, "link.ts")
	defer scanservice.EnableGit()()
	files, listed := system.ListNonLinkFiles(directory)
	if !listed || !slices.Equal(files, []string{"regular.ts"}) {
		t.Errorf("listed %v: %v", listed, files)
	}
}

func TestBaseReadsKeepTextAndReportMissingFiles(t *testing.T) {
	files := map[string]string{"src/unicode.ts": "export const greeting = 'مرحبا \\u0041 — ✓';\n", "src/empty.ts": ""}
	directory := committedProject(t, files)
	defer scanservice.EnableGit()()
	run := &comparisonRun{directory: directory, base: "HEAD"}
	for name, text := range files {
		if read, found := run.readAtBase(name); !found || read != text {
			t.Errorf("%s: %q, %v", name, read, found)
		}
	}
	if _, found := run.readAtBase("src/absent.ts"); found {
		t.Error("a file missing at the base was read")
	}
}
