package coreboundary

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestDefaultClauseThrowIsAGuard(t *testing.T) {
	checkProofs(t, "throw-non-error", evidence.ThrownSentence, `export function run(kind: string) {
  switch (kind) {
    case "a": throw "Kind a is not supported." // proven
    default: throw "Unknown kind given."
  }
}`, errorValues)
}

func TestUnheardLaunchInTestFiles(t *testing.T) {
	const source = `import { spawn } from "child_process";
export function run(command: string) { spawn(command); }`
	for file, want := range map[string]bool{
		"src/launch.ts": true, "scripts/test-launch.ts": false, "vectors/launch.ts": true,
		"e2e/launch.ts": false, "packages/app/fixtures/launch.ts": false,
	} {
		project := testprogram.New(t, map[string]string{file: source})
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
		proven := false
		for _, finding := range CheckChildProcesses(context, file) {
			proven = proven || finding.String("confidence") == "confirmed"
		}
		if proven != want {
			t.Errorf("%s: proven = %t, want %t", file, proven, want)
		}
	}
}
