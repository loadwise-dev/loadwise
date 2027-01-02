package coresuspicious_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coresuspicious"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestErrorWalkTriggers(t *testing.T) {
	const file = "service.ts"
	for _, example := range []struct {
		source            string
		swallowed, values int
	}{
		{`export function sum(left: number, right: number) { return left + right; }`, 0, 0},
		{`try { save() } catch {}`, 1, 0},
		{`try { save() } catch (err) { console.error(err.message) }`, 0, 1},
		{`throw "failed";`, 0, 1},
		{`Promise.reject(1).then(undefined, () => {});`, 1, 0},
		{`Promise.reject(1).ca\u0074ch(() => {});`, 1, 0},
		{`Promise.reject(1)["th\x65n"](undefined, () => {});`, 1, 0},
		{`const label = "try catch throw then";`, 0, 0},
	} {
		project := testprogram.New(t, map[string]string{file: example.source})
		checked := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
		parsed := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/service.ts", Path: "/service.ts"}, example.source, core.ScriptKindTS)
		standalone := rule.NewContext(project.Engine.Scan, nil, parsed, "rel")
		for _, context := range []*rule.Context{checked, standalone} {
			if got := len(coresuspicious.CheckSwallowedErrors(context, file, nil)); got != example.swallowed {
				t.Errorf("standalone=%t source=%s: got %d swallowed errors, want %d", context == standalone, example.source, got, example.swallowed)
			}
		}
		if got := len(coreboundary.CheckErrorValues(checked, file, true, false)); got != example.values {
			t.Errorf("source=%s: got %d error values, want %d", example.source, got, example.values)
		}
	}
}
