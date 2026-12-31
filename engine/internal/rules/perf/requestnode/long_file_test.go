package requestnode

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestManyListenCallsInOneLongFile(t *testing.T) {
	const calls = 15_000
	project := testprogram.New(t, map[string]string{"main.ts": "declare const renderer: any, title: any;\n" +
		strings.Repeat("{ function open() { renderer.listen('window', 'resize', 'app', \"menu\", title); } }\n", calls) +
		"import express from 'express';\nconst app = express();\napp.listen(80);\n"})
	file := project.File(t, "main.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
	started := 0
	jsretest.FinishesSoon(t, func() {
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) && requestsql.StartedServerFramework(context.FS(), node, context.Checker) != nil {
				started++
			}
		}
	})
	if started != 1 {
		t.Errorf("%d server starts found, want 1", started)
	}
}
