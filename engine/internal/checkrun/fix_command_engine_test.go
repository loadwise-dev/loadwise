package checkrun

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

// The fix command of a report repeats --engine, so running it scans with the engine the report names.
func TestStandaloneFixCommandRepeatsTheEngineChoice(t *testing.T) {
	context := &Context{Env: &finish.Env{Path: nodepath.Posix}}
	for _, test := range []struct {
		command string
		argv    []string
		want    string
	}{
		{"perf", []string{"--engine", "go", "app source.ts"}, "npx loadwise perf --engine go 'app source.ts'"},
		{"rel", []string{"--engine", "go", "app source.ts"}, "npx loadwise rel --engine go 'app source.ts'"},
		{"a11y", []string{"--engine", "go", "app source.ts"}, "npx loadwise a11y --engine go 'app source.ts'"},
		{"perf", []string{"app source.ts"}, "npx loadwise perf 'app source.ts'"},
		{"a11y", []string{"--engine", "auto", "app source.ts"}, "npx loadwise a11y 'app source.ts'"},
	} {
		args, err := parseStandalone(test.command, test.argv, false)
		if err != nil {
			t.Errorf("%s %q: %v", test.command, test.argv, err)
			continue
		}
		run := &standaloneRun{context: context, args: args}
		if got := run.fixCommand(test.command, ""); got != test.want {
			t.Errorf("%s %q: got %q, want %q", test.command, test.argv, got, test.want)
		}
	}
}
