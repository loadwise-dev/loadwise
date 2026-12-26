package checkrun

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// A Go stack overflow ends the process with every finding, so these files must be refused and not walked.
const overflowingDepth = 1 << 19

const hostileHead = "import express from 'express'\nimport { PrismaClient } from '@prisma/client'\nconst db = new PrismaClient()\nconst app = express()\n"

const hostileWork = "app.get('/x', async (req, res) => { for (const id of req.body.ids) { await db.user.findUnique({ where: { id } }); eval(req.body.code) } })\n"

func nested(opening, closing, core string, depth int) string {
	return strings.Repeat(opening, depth) + core + strings.Repeat(closing, depth)
}

// inHandler is a request handler over one expression of request data, so the request rules walk all of it.
func inHandler(expression string) string {
	return hostileHead + "app.get('/y', async (req, res) => { const value = " + expression + "\n res.send(value) })\n"
}

// nestedShapes are files nested roughly `levels` tree levels deep, one per way the parser and the rules recurse.
func nestedShapes(levels int) map[string]string {
	half := levels / 2
	return map[string]string{
		"blocks.ts":    hostileHead + nested("{", "}", hostileWork, levels),
		"ifs.ts":       hostileHead + nested("if (app) ", "", hostileWork, levels),
		"elseif.ts":    hostileHead + strings.Repeat("if (app) {} else ", levels) + hostileWork,
		"functions.ts": hostileHead + nested("function f() {", "}", hostileWork, half),
		"parens.ts":    inHandler(nested("(", ")", "req.body.a", levels)),
		"binary.ts":    inHandler("'select ' + " + strings.Repeat("req.body.a + ", levels) + "1; db.$queryRawUnsafe(value)"),
		"member.ts":    inHandler("req.body" + strings.Repeat(".a", levels)),
		"calls.ts":     inHandler("fetch(req.query.u)" + strings.Repeat(".then(x => x)", half)),
		"ternary.ts":   inHandler(strings.Repeat("req.a ? 1 : ", levels) + "2"),
		"objects.ts":   inHandler(nested("{a:", "}", "req.body", half)),
		"arrays.ts":    inHandler(nested("[", "]", "await fetch(req.query.u)", levels)),
		"unary.ts":     inHandler(strings.Repeat("!", levels) + "req.body.a"),
		"templates.ts": inHandler(nested("`${", "}`", "req.body.a", levels/3) + "; db.$queryRawUnsafe(value)"),
		"types.ts":     "export type Deep = " + nested("Array<", ">", "string", half) + "\n",
		"jsx.tsx":      "export const Deep = () => " + nested("<div>", "</div>", "<img src='a'/>", half) + "\n",
	}
}

func TestParserRefusesWhatWouldOverflowTheStack(t *testing.T) {
	shapes := nestedShapes(overflowingDepth)
	shapes["open.ts"] = strings.Repeat("(", overflowingDepth)
	shapes["jsdoc.js"] = "/** @type {" + nested("(", ")", "number", overflowingDepth) + "} */\nexport const x = 1\n"
	shapes["new.ts"] = strings.Repeat("new ", overflowingDepth) + "A\n"
	shapes["keyof.ts"] = "export type K = " + strings.Repeat("keyof ", overflowingDepth) + "A\n"
	shapes["namespace.ts"] = "namespace a" + strings.Repeat(".a", overflowingDepth) + " {}\n"
	shapes["deep.json"] = nested("[", "]", "1", overflowingDepth)
	shapes["large.ts"] = strings.Repeat("a()\n", parser.MaxSourceBytes/4+1)
	for name, text := range shapes {
		t.Run(name, func(t *testing.T) {
			options := ast.SourceFileParseOptions{FileName: "/" + name, Path: "/" + "hostile"}
			file := parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(name))
			diagnostics := file.Diagnostics()
			if len(diagnostics) != 1 || diagnostics[0].Code() < 100_000 {
				t.Fatalf("want the one refusal of Loadwise, got %d diagnostics", len(diagnostics))
			}
		})
	}
}

func TestAFileOfInvalidCharactersKeepsFewDiagnostics(t *testing.T) {
	options := ast.SourceFileParseOptions{FileName: "/nul.ts", Path: "/nul.ts"}
	file := parser.ParseSourceFile(options, strings.Repeat("\x00", 1<<16), core.ScriptKindTS)
	if count := len(file.Diagnostics()); count == 0 || count > 100 {
		t.Fatalf("got %d diagnostics", count)
	}
}

func TestEveryRuleSurvivesTheNestingLimit(t *testing.T) {
	files := map[string]string{"package.json": `{"dependencies":{"express":"4","@prisma/client":"5"}}`}
	for name, text := range nestedShapes(parser.MaxNesting - 50) {
		files["src/"+name] = text
	}
	result := runMode(t, writeProject(t, files), []string{"--all-findings"})
	for _, refusal := range []string{"nested more than", "checker failed", "for that analyzer"} {
		if strings.Contains(result.Stderr, refusal) {
			t.Fatalf("a file under the limit was not analyzed: %s", result.Stderr)
		}
	}
	if !strings.Contains(result.Stdout, "code-injection") {
		t.Fatalf("no findings: %s", result.Stdout)
	}
}

func TestARefusedFileLeavesTheOtherFindings(t *testing.T) {
	files := map[string]string{
		"package.json":   `{"dependencies":{"express":"4","@prisma/client":"5"}}`,
		"src/canary.ts":  hostileHead + hostileWork,
		"src/deep.ts":    "export const x = " + nested("(", ")", "1", overflowingDepth) + "\n",
		"src/chain.ts":   "export const x = a" + strings.Repeat(".b", overflowingDepth) + "\n",
		"src/large.js":   strings.Repeat("a()\n", parser.MaxSourceBytes/4+1),
		"src/invalid.ts": strings.Repeat("\x00", 1<<20),
	}
	result := runMode(t, writeProject(t, files), []string{"--all-findings"})
	if result.Code != 2 {
		t.Fatalf("exit %d, want 2: %s", result.Code, result.Stderr)
	}
	for _, file := range []string{"src/deep.ts", "src/chain.ts", "src/large.js", "src/invalid.ts"} {
		if !strings.Contains(result.Stderr, file) {
			t.Errorf("%s is not listed as skipped: %s", file, result.Stderr)
		}
	}
	if !strings.Contains(result.Stdout, "code-injection") {
		t.Fatalf("the other file lost its findings: %s", result.Stdout)
	}
}

func TestFixesPerFileAreBounded(t *testing.T) {
	const loops = 600
	files := map[string]string{
		"package.json": `{"dependencies":{"@prisma/client":"5"}}`,
		"src/loops.ts": "import { PrismaClient } from '@prisma/client'\nconst db = new PrismaClient()\n" +
			"export async function load(ids: string[]) {\n" +
			strings.Repeat("for (const id of ids) { await db.user.findUnique({ where: { id } }) }\n", loops) + "}\n",
	}
	result := runMode(t, writeProject(t, files), []string{"--all-findings", "--json"})
	findings := strings.Count(result.Stdout, `"ruleId": "prisma-query-in-loop"`)
	fixes := strings.Count(result.Stdout, `"changes": [`)
	if findings != loops || fixes == 0 || fixes > 500 {
		t.Fatalf("%s findings and %s fixes", strconv.Itoa(findings), strconv.Itoa(fixes))
	}
}

// Each of these took minutes: a walk per function, per access, per unresolved name or per index of the whole file.
func TestQuadraticInputsFinish(t *testing.T) {
	const count = 4_000
	var functions strings.Builder
	for index := range count {
		functions.WriteString("export function f" + strconv.Itoa(index) + "(a) { return undeclared.query('select ' + a) }\n")
	}
	files := map[string]string{
		"package.json":         `{"dependencies":{"express":"4","pg":"8"}}`,
		"src/functions.js":     "const db = require('pg')\n" + functions.String(),
		"src/chain.ts":         inHandler("req.body" + strings.Repeat(".a", parser.MaxNesting-50)),
		"migrations/1_all.sql": strings.Repeat("CREATE INDEX i ON t(a);\n", 10*count),
	}
	start := time.Now()
	runMode(t, writeProject(t, files), []string{"--all-findings"})
	// Seconds when linear; the limit leaves room for a busy machine.
	if elapsed := time.Since(start); elapsed > time.Minute {
		t.Fatalf("took %v", elapsed)
	}
}
