package lintcheck

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Strict mode also rejects the remaining migration placeholders.
const strictEnvironment = "LOADWISE_LINT_STRICT"

const sampleSource = `package sample

import (
	"os"
	fp "path/filepath"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func use() {
	_, _ = os.Getwd()
	_ = fp.Abs
	panic(rule.NotPorted("U", "F"))
	getwd := os.Getwd
	_ = getwd
}
`

func TestScanSourceFindsForbiddenAndNotPortedCalls(t *testing.T) {
	violations, err := ScanSource("sample.go", []byte(sampleSource), ModulePath+"/internal/rules/perf/sample")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, violation := range violations {
		got = append(got, violation.Symbol)
	}
	want := "os.Getwd fp.Abs rule.NotPorted os.Getwd"
	if strings.Join(got, " ") != want {
		t.Fatalf("got %v, want %s", got, want)
	}
}

func TestScanSourceReadsGoImportLiterals(t *testing.T) {
	for _, literal := range []string{`"os"`, "`os`", `"\x6fs"`} {
		source := "package sample\nimport disk " + literal + "\nvar read = disk.ReadFile\nvar missing = disk.ErrNotExist\n"
		violations, err := ScanSource("sample.go", []byte(source), ModulePath+"/internal/rules/perf/sample")
		if err != nil {
			t.Fatal(err)
		}
		if len(violations) != 1 || violations[0].Symbol != "disk.ReadFile" || violations[0].Line != 3 {
			t.Errorf("import %s: got %v, want only disk.ReadFile on line 3", literal, violations)
		}
	}
}

func TestScanSourceAllowsTheEngineAndTheRulePackage(t *testing.T) {
	engine, err := ScanSource("fs.go", []byte(sampleSource), ModulePath+"/internal/engine/scanservice")
	if err != nil {
		t.Fatal(err)
	}
	for _, violation := range engine {
		if violation.Symbol != notPortedCall {
			t.Fatalf("the engine may use %s", violation.Symbol)
		}
	}
	for _, forbiddenPackage := range []string{"/internal/enginehelpers", "/internal/rules/maint/quality", "/internal/shared/coreboundary"} {
		if len(violationsOf(t, ModulePath+forbiddenPackage)) != len(violationsOf(t, ModulePath+"/internal/rules/perf/sample")) {
			t.Fatalf("%s may not use the forbidden calls", forbiddenPackage)
		}
	}
	definition, err := ScanSource("notported.go", []byte(sampleSource), ModulePath+"/internal/rule")
	if err != nil {
		t.Fatal(err)
	}
	for _, violation := range definition {
		if violation.Symbol == notPortedCall {
			t.Fatalf("the rule package defines NotPorted")
		}
	}
	git, err := ScanSource("git_runner.go", []byte(sampleSource), ModulePath+"/internal/shared/system")
	if err != nil {
		t.Fatal(err)
	}
	for _, violation := range git {
		if violation.Symbol != notPortedCall {
			t.Fatalf("system/git*.go may use %s", violation.Symbol)
		}
	}
}

func violationsOf(t *testing.T, importPath string) []Violation {
	t.Helper()
	violations, err := ScanSource("sample.go", []byte(sampleSource), importPath)
	if err != nil {
		t.Fatal(err)
	}
	return violations
}

func binaryViolations(t *testing.T) (forbidden []Violation, notPorted []Violation) {
	t.Helper()
	packages, err := Dependencies(os.Getenv("LOADWISE_GO"), "../..")
	if err != nil {
		t.Fatal(err)
	}
	if len(packages) < 10 {
		t.Fatalf("the binary's dependency list holds only %d packages of the module", len(packages))
	}
	for _, dependency := range packages {
		if strings.HasPrefix(dependency.ImportPath, ModulePath+"/internal/tsgo/") {
			t.Fatalf("lint scope includes the private compiler dependency %s", dependency.ImportPath)
		}
	}
	forbidden, notPorted, err = Check(packages)
	if err != nil {
		t.Fatal(err)
	}
	return forbidden, notPorted
}

func report(t *testing.T, title string, violations []Violation) {
	t.Helper()
	if len(violations) == 0 {
		return
	}
	lines := make([]string, len(violations))
	for index, violation := range violations {
		lines[index] = violation.String()
	}
	t.Logf("%s: %d\n%s", title, len(violations), strings.Join(lines, "\n"))
}

func TestBinaryUsesNoForbiddenFileSystemCalls(t *testing.T) {
	forbidden, _ := binaryViolations(t)
	report(t, "forbidden file system and working directory calls in packages the binary links", forbidden)
	if len(forbidden) > 0 {
		t.Fail()
	}
}

func permitsMigrationPlaceholders(violations []Violation, strict bool) bool {
	const remainingPlaceholders = 4
	if strict || len(violations) > remainingPlaceholders {
		return len(violations) == 0
	}
	for _, violation := range violations {
		if !strings.HasSuffix(filepath.ToSlash(violation.File), "/internal/analyzers/sec/analyze.go") {
			return false
		}
	}
	return true
}

func TestMigrationPlaceholdersAreRestricted(t *testing.T) {
	remaining := Violation{File: "engine/internal/analyzers/sec/analyze.go"}
	if !permitsMigrationPlaceholders([]Violation{remaining}, false) ||
		permitsMigrationPlaceholders([]Violation{remaining}, true) ||
		permitsMigrationPlaceholders([]Violation{{File: "engine/internal/rules/example.go"}}, false) ||
		permitsMigrationPlaceholders([]Violation{remaining, remaining, remaining, remaining, remaining}, false) {
		t.Fatal("only the outstanding migration placeholders should be advisory")
	}
}

func TestBinaryHasNoNotPortedCalls(t *testing.T) {
	_, notPorted := binaryViolations(t)
	report(t, "rule.NotPorted calls in packages the binary links", notPorted)
	if !permitsMigrationPlaceholders(notPorted, os.Getenv(strictEnvironment) == "1") {
		t.Fail()
	}
}

func TestViolationsAreSortedIntoTheirKind(t *testing.T) {
	found := []Violation{{Symbol: "os.ReadFile", Line: 1}, {Symbol: notPortedCall, Line: 2}}
	forbidden, notPorted := appendByKind(nil, nil, found)
	if len(forbidden) != 1 || forbidden[0].Line != 1 || len(notPorted) != 1 || notPorted[0].Line != 2 {
		t.Fatalf("forbidden %v, notPorted %v", forbidden, notPorted)
	}
}
