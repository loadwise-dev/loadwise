package checkrun

import (
	"strconv"
	"strings"
	"testing"
)

func TestEmptyConfigErrorIsExpected(t *testing.T) {
	if !isExpectedCheckerError("tsconfig.json(2,11) The 'files' list in config file '/repo/tsconfig.json' is empty.") {
		t.Fatal("empty files list should not request a crash report")
	}
	if isExpectedCheckerError("tsconfig.json(2,11) internal assertion failed") {
		t.Fatal("unexpected errors should still include a crash hint")
	}
}

// The compiler's words about a config the user wrote, as the check prints them.
func TestAMalformedCompilerConfigIsAUserMistake(t *testing.T) {
	for name, config := range map[string]string{
		"include is text": `{"include":"src"}`, "extends is a number": `{"extends":5}`,
		"option of another type": `{"compilerOptions":{"strict":"yes"}}`, "not an object": `[]`,
	} {
		t.Run(name, func(t *testing.T) {
			project := writeProject(t, map[string]string{"package.json": `{"name":"p"}`, "tsconfig.json": config, "src/a.ts": "export const a = 1;\n"})
			result := runMode(t, project, []string{"--only", "perf,rel"})
			if result.Code != invalidInputCode || !strings.Contains(result.Stderr, "tsconfig.json(1,") {
				t.Errorf("exit code %d, stderr %q", result.Code, result.Stderr)
			}
			if strings.Contains(result.Stderr, unexpectedErrorNote) || strings.Contains(result.Stderr, debugNote) {
				t.Errorf("a config mistake is called a fault of Loadwise: %q", result.Stderr)
			}
		})
	}
}

func TestInheritanceMistakesOfALoadwiseConfigAreUserMistakes(t *testing.T) {
	circular := map[string]string{"loadwise.config.json": `{"extends":"./other.json"}`, "other.json": `{"extends":"./loadwise.config.json"}`}
	long := map[string]string{"loadwise.config.json": `{"extends":"./c0.json"}`}
	for index := range 40 {
		long["c"+strconv.Itoa(index)+".json"] = `{"extends":"./c` + strconv.Itoa(index+1) + `.json"}`
	}
	for want, files := range map[string]map[string]string{"Circular config inheritance at ": circular, "Config inheritance exceeds ": long} {
		files["package.json"], files["src/a.ts"] = `{"name":"p"}`, "export const a = 1;\n"
		result := runMode(t, writeProject(t, files), []string{"--only", "maint"})
		if result.Code != invalidInputCode || !strings.Contains(result.Stderr, want) || strings.Contains(result.Stderr, unexpectedErrorNote) {
			t.Errorf("%s: exit code %d, stderr %q", want, result.Code, result.Stderr)
		}
	}
	if !isExpectedCheckerError("/repo/pack.json: duplicate inherited rule ID mine.") {
		t.Error("a rule ID of two packs is no fault of Loadwise")
	}
}
