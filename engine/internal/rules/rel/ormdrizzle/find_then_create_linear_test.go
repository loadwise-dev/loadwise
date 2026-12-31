package ormdrizzle

import (
	"strconv"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// findThenCreateReports lists the reported inserts of a function body as `create(...)` texts, in source order.
func findThenCreateReports(t *testing.T, body string) []string {
	t.Helper()
	project := testprogram.New(t, map[string]string{
		"node_modules/ioredis/index.d.ts": `export class Redis {
	get(key: string): Promise<string | null>;
	set(key: string, value: string): Promise<string>;
}`,
		"claims.ts": `import { Redis } from "ioredis";
declare const redis: Redis; declare const condition: boolean; declare function work(): Promise<void>;
export async function claim(id: string) {
` + body + "\n}\n",
	})
	file := project.File(t, "claims.ts")
	project.Engine.FS = &programFS{project.FS, project.Engine}
	project.Engine.Scan.FS = project.Engine.FS
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	reports := []string{}
	context.Reporter = func(context *rule.Context, report rule.Report) {
		reports = append(reports, context.NodeText(tsx.Parent(tsx.Parent(report.Node))))
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			Check(node, context)
		}
	}
	return reports
}

func TestCreationThatDependsOnTheLookup(t *testing.T) {
	const read, claim = "const held = await redis.get(id); ", "await redis.set(id, '1'); "
	for _, test := range []struct {
		body    string
		depends bool
	}{
		{read + "if (held) return; " + claim, true},
		{read + "if (held) { await work(); throw new Error(); } " + claim, true},
		{read + "if (!held) { await work(); { " + claim + "} }", true},
		{read + "if (held !== null) { } else " + claim, true},
		{read + "if (held) { } else if (condition) " + claim, true},
		{"if (await redis.get(id)) return; " + claim, true},
		{"if (condition || !(await redis.get(id))) " + claim, true},
		{read + "if (condition) { if (held) return; " + claim + "}", true},
		{read + "while (condition) { if (held) return; await work(); } " + claim, false},
		{read + "if (condition) { if (held) return; } " + claim, false},
		{read + "if (held) { return; } else { await work(); } " + claim, false},
		{read + "if (held) " + claim, false},
		{read + "if (held && condition) return; " + claim, true},
		{read + "if (held || condition) return; " + claim, false},
		{read + claim + "if (held) return;", false},
		{read + "[1].forEach(() => { if (held) return; }); " + claim, false},
		{read + claim, false},
	} {
		if got := findThenCreateReports(t, test.body); (len(got) == 1) != test.depends {
			t.Errorf("%s\n reported %q, want a report: %t", test.body, got, test.depends)
		}
	}
}

func TestLookupsOfOneLongFunction(t *testing.T) {
	const pairs = 3_000
	var body strings.Builder
	for index := range pairs {
		held := "held" + strconv.Itoa(index)
		body.WriteString("if (condition) { const " + held + " = await redis.get(id); if (" + held + ") return; await redis.set(id, '1'); }\n")
	}
	jsretest.FinishesSoon(t, func() {
		if got := findThenCreateReports(t, body.String()); len(got) != pairs {
			t.Errorf("%d claims reported, want %d", len(got), pairs)
		}
	})
}
