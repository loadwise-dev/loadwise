package engine

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
)

func TestShardToolingKeepsFileOrderWithoutRepeatingProofs(t *testing.T) {
	first, second := &rule.Program{}, &rule.Program{}
	results := make([]fileResult, 4)
	record := func(program *rule.Program, index int, file, name string) {
		schema.SchemaInventory(program).ToolingFunctions.Set(file, jskit.NewSet(name))
		results[index].tooling = takeToolingFunctions(program)
	}
	// The second shard finishes first. The reply still follows the input order.
	record(second, 1, "b.ts", "build")
	record(first, 0, "a.ts", "emit")
	record(first, 2, "c.ts", "write")
	results[3].tooling = takeToolingFunctions(first)
	if len(results[2].tooling) != 1 || len(results[3].tooling) != 0 {
		t.Errorf("later files repeated earlier proofs: %v, %v", results[2].tooling, results[3].tooling)
	}
	got, err := json.Marshal(toolingFunctionEntries(results))
	if err != nil || string(got) != `[["a.ts",["emit"]],["b.ts",["build"]],["c.ts",["write"]]]` {
		t.Fatalf("tooling records: %s, %v", got, err)
	}
}
