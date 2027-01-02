package requestnode

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestCallerFilesVerifyLongCommentCandidates(t *testing.T) {
	const importService = "import {loadRows} from './service'; "
	reference := importService + "loadRows /*" + strings.Repeat("x", 1024) + "*/"
	project := testprogram.New(t, map[string]string{
		"service.ts":    "export function loadRows(id: number) { return id; }",
		"bare.ts":       reference + ";",
		"unrelated.ts":  reference + "; Math.random();",
		"controller.ts": reference + " (42);",
	})
	file := project.File(t, "service.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")
	state := hotPathStateOf(context)
	if files := state.callerFiles(context, "loadRows"); len(files) != 2 {
		t.Fatalf("expected only the declaration and controller, got %d files", len(files))
	}
	search := state.searchCallers(context, file.Statements.Nodes[0], false)
	if !search.complete || len(search.calls) != 1 || search.calls[0].Arguments()[0].Text() != "42" {
		t.Fatalf("expected one verified caller, got %d complete=%t", len(search.calls), search.complete)
	}
}
