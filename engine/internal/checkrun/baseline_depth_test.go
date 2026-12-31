package checkrun

import (
	"strings"
	"testing"
)

// JavaScript's parser would accept this text, so the baseline must not be called invalid JSON.
func TestABaselineNestedPastTheLimitIsNamed(t *testing.T) {
	const depth = 200_000
	files := map[string]string{"package.json": `{"name":"p"}`, "deep.json": strings.Repeat("[", depth) + strings.Repeat("]", depth)}
	project := writeProject(t, files)
	result := runMode(t, project, []string{"--only", "perf,rel", "--baseline=deep.json"})
	stderr := strings.ReplaceAll(neutralPaths(result.Stderr, project), `\`, "/")
	want := "Baseline file is nested too deeply to read: <project>/deep.json. Fix the file, or delete it and record a new one with --write-baseline.\n"
	if result.Code != invalidInputCode || stderr != want {
		t.Errorf("exit code %d, stderr\n%s\nwant\n%s", result.Code, stderr, want)
	}
}
