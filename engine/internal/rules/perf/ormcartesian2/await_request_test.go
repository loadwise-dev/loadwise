package ormcartesian2

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestEarlyExitPreservesRequestWrites(t *testing.T) {
	for _, test := range []struct {
		name, before, arguments string
		read                    bool
	}{
		{"URL", "", "url", true},
		{"URL object", "", "new URL('/catalog', url)", true},
		{"read with signal", "", "new Request(url), { signal }", true},
		{"write", "", "new Request(url, {method:'POST'})", false},
		{"aliased write", "const payload = new Request(url, {method:'pAtCh'});", "payload, {cache:'no-store'}", false},
		{"unknown init", "", "new Request(url, init)", false},
		{"unknown method", "", "new Request(url, {method})", false},
		{"body", "", "url, {body:payload}", false},
		{"local Request", "class Request {}", "new Request(url)", false},
		{"local fetch", "const fetch = write;", "url", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			source := "async function request(enabled:boolean, url:string){" + test.before + " const reply = await fetch(" + test.arguments + "); if (!enabled) return; return reply; }"
			const filename = "request.ts"
			project := testprogram.New(t, map[string]string{filename: source}, func(options *core.CompilerOptions) { options.NoLib = core.TSTrue })
			file := project.File(t, filename)
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
			found := false
			context.Reporter = func(_ *rule.Context, report rule.Report) { found = found || report.RuleID == earlyExitRuleID }
			for _, node := range tsx.Preorder(file) {
				if ast.IsCallExpression(node) {
					Check(context, node)
				}
			}
			if found != test.read {
				t.Errorf("reported %v, want %v", found, test.read)
			}
		})
	}
}
