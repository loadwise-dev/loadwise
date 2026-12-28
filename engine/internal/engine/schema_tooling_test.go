package engine_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	_ "github.com/loadwise-dev/loadwise/engine/internal/registry"
)

// The first case of test/performance/tooling-fs-context.test.ts.
var schemaToolingProject = map[string]string{
	"package.json": `{"private":true,"scripts":{"schema":"cross-env GENERATE_GQL_SCHEMA=true node main.js"}}`,
	"main.ts": `import { emitSchema as generate } from './schema.js';
function startServer() {}
if (!process.env.GENERATE_GQL_SCHEMA) {
  startServer();
} else {
  generate();
}
`,
	"schema.ts": `import { writeFileSync } from 'node:fs';
export async function emitSchema() {
  await Promise.resolve();
  writeFileSync('schema.graphql', 'type Query { ready: Boolean }');
}
`,
}

func TestProgramJobRecordsAndEnablesSchemaTooling(t *testing.T) {
	root := t.TempDir()
	for name, text := range schemaToolingProject {
		if err := os.WriteFile(filepath.Join(root, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	inputs := []string{filepath.Join(root, "main.ts"), filepath.Join(root, "schema.ts")}
	for _, checkers := range []int{1, 2} {
		t.Setenv("LOADWISE_PROGRAM_CHECKERS", strconv.Itoa(checkers))
		request := &protocol.Request{
			Version: protocol.Version, CurrentDirectory: root, Pillars: []string{"performance"}, OmitInputs: true,
			Jobs: []protocol.Job{{Roots: inputs, Inputs: inputs, RecordsSchemaToolingFiles: true, EnablesSchemaTooling: true}},
		}
		var output bytes.Buffer
		if err := engine.Run(request, &output); err != nil {
			t.Fatal(err)
		}
		var outcome *protocol.Outcome
		for line := range strings.SplitSeq(strings.TrimSpace(output.String()), "\n") {
			var reply protocol.Reply
			if err := json.Unmarshal([]byte(line), &reply); err != nil {
				t.Fatalf("%v: %s", err, line)
			}
			if reply.Outcome != nil {
				outcome = reply.Outcome
			}
		}
		if outcome == nil {
			t.Fatal(output.String())
		}
		// A finding does not read back from JSON, so the reason is looked for in the reply as written.
		if !strings.Contains(output.String(), "configured schema-generation branch") {
			t.Errorf("%d checkers: no contextual reason in %s", checkers, output.String())
		}
		uses, _ := json.Marshal(outcome.SchemaUses)
		functions, _ := json.Marshal(outcome.ToolingFunctions)
		if !strings.Contains(string(uses), `[["emitSchema",1]]`) || !strings.Contains(string(functions), `["emitSchema"]`) {
			t.Errorf("%d checkers: uses %s, tooling functions %s", checkers, uses, functions)
		}
	}
}
