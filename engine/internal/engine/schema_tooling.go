package engine

import (
	"encoding/json"
	"runtime"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// startSchemaTooling is what scanJob of program-job.ts does for schema tooling before the analyzers run. It returns the
// outcome's schemaUses: [file, [[export, programs]]] for each file whose exports the program uses.
func startSchemaTooling(job *protocol.Job, program *rule.Program) []json.RawMessage {
	uses := []json.RawMessage{}
	if job.RecordsSchemaToolingFiles {
		programsForFile := jskit.NewMap[string, *jskit.Map[string, int]]()
		perfanalysis.RecordProgramFiles(program, programsForFile, schemaUseKey)
		for _, file := range programsForFile.Keys() {
			counts, _ := programsForFile.Get(file)
			names := [][2]any{}
			for _, name := range counts.Keys() {
				count, _ := counts.Get(name)
				names = append(names, [2]any{name, count})
			}
			entry, _ := json.Marshal([2]any{file, names})
			uses = append(uses, entry)
		}
	}
	if job.EnablesSchemaTooling {
		perfanalysis.EnableSchemaTooling(program)
	}
	return uses
}

// schemaUseKey is resolveKey of program-job.ts, which the planner's lookups of a finding's file must match.
func schemaUseKey(file string) string {
	if runtime.GOOS == "darwin" {
		return jskit.ToLowerCase(system.FileKey(file))
	}
	return system.FileKey(file)
}

// toolingFunction is a function the program proved to run only in schema tooling.
type toolingFunction struct{ file, name string }

func toolingFunctionsOf(program *rule.Program) []toolingFunction {
	functions := []toolingFunction{}
	byFile := schema.SchemaInventory(program).ToolingFunctions
	for _, file := range byFile.Keys() {
		names, _ := byFile.Get(file)
		for _, name := range names.Values() {
			functions = append(functions, toolingFunction{file, name})
		}
	}
	return functions
}

// toolingFunctionEntries is the outcome's toolingFunctions, [file, [names]], from what each input's program had proven.
func toolingFunctionEntries(results []fileResult) []json.RawMessage {
	byFile := jskit.NewMap[string, *jskit.Set[string]]()
	for _, result := range results {
		for _, function := range result.tooling {
			names, ok := byFile.Get(function.file)
			if !ok {
				names = jskit.NewSet[string]()
				byFile.Set(function.file, names)
			}
			names.Add(function.name)
		}
	}
	entries := []json.RawMessage{}
	for _, file := range byFile.Keys() {
		names, _ := byFile.Get(file)
		entry, _ := json.Marshal([2]any{file, names.Values()})
		entries = append(entries, entry)
	}
	return entries
}
