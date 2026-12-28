package analysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestImportNamingTheWrittenTwinIsNoCycle(t *testing.T) {
	self := []model.ModuleEdge{{From: "src/text.ts", To: "src/text.ts", Line: 1, Column: 1}}
	if got := CheckGraph(GraphInput{Files: []string{"src/text.ts", "src/text.js"}, Edges: self}); len(got) != 0 {
		t.Errorf("a JavaScript file of the same name answers the import, got %v", got)
	}
	if got := CheckGraph(GraphInput{Files: []string{"src/text.ts"}, Edges: self}); len(got) == 0 {
		t.Error("a module importing itself is still a cycle")
	}
	compiled := append(self, model.ModuleEdge{From: "src/text.js", To: "src/text.js", Line: 1, Column: 1})
	if got := CheckGraph(GraphInput{Files: []string{"src/text.ts", "src/text.js"}, Edges: compiled}); len(got) != 2 {
		t.Errorf("compiled output repeats a real self-import, so both stay reported, got %v", got)
	}
	back := append(self, model.ModuleEdge{From: "src/text.js", To: "src/text.ts", Line: 1, Column: 1})
	if got := CheckGraph(GraphInput{Files: []string{"src/text.ts", "src/text.js"}, Edges: back}); len(got) == 0 {
		t.Error("a cycle through the written file is still reported")
	}
}
