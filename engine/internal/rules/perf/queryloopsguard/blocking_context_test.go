package queryloopsguard

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestBlockingServerStartup(t *testing.T) {
	const helper = `import * as worker from "bcrypt"
function prepare(input: string) { return worker.hashSync(input, 10) }
export function initialize(input: string) { return prepare(input) }`
	const source = `import { initialize } from "./helper"
import * as worker from "bcrypt"
const express = require("express")
const app = express()
declare const input: string
app.listen(3001, async () => {
  await initialize(input)
  worker.hashSync(input, 10)
  app.post("/inside", async (req, res) => res.send(initialize(req.body)))
  app.get("/inner", (_, res) => res.send(initialize(input)))
})
app.get("/boot", async (_, res) => res.send(await initialize(input)))
app.post("/direct", (req, res) => res.send(worker.hashSync(req.body, 10)))
const other = { listen(port, handler) {} }
other.listen(3001, async () => initialize(input))
`
	project := testprogram.New(t, map[string]string{"server.ts": source, "helper.ts": helper})
	file := project.File(t, "server.ts")
	context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
	var lines []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		lines = append(lines, tsx.ECMALine(file, tsx.Start(file, report.Node))+1)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			CheckPasswordHashing(node, context)
		}
	}
	if !slices.Equal(lines, []int{9, 10, 12, 13, 15}) {
		t.Errorf("expected only request handlers and the unrelated listener, got lines %v", lines)
	}
}

func TestBlockingHelperContexts(t *testing.T) {
	const helper = `import * as worker from "bcrypt"
declare const input: string
export function run(value: string): string {
  const setup = worker.genSaltSync()
  return worker.hashSync(value, setup)
}
export function build(): string { return run(input) }
export class Item {}
function matches() { return worker.compareSync(input, input) }
export function dispatch(value: Item | string) {
  if (value instanceof Item) return build()
  return matches()
}
export function single() { return matches() }`
	const source = `import { run, build, dispatch, single, Item } from "./helper"
import * as worker from "bcrypt"
declare const input: string
async function standalone() { return worker.genSaltSync(10) }
async function paired(req) {
  const setup = worker.genSaltSync(10)
  return worker.hashSync(req.input, setup)
}
async function check(req) { return worker.compareSync(req.input, input) }
async function endpoint(req) { return run(req.input) }
async function create(item: Item) { return dispatch(item) }
async function compare(value: string) { return dispatch(value) }
async function direct(req) { return single() }
async function service(options: { value?: string } = {}) { if (input) return options.value ?? build() }
function adapter() {
  let cached: string | undefined
  let reset, forRequest, direct, updated
  return {
    async batch(item) { if (item) { cached ??= build(); return cached } },
    async perItem(item) { let local; if (item) local ??= build() },
    async retry(item) { if (item) reset ??= build(); reset = undefined },
    async route(request) { if (request) forRequest ??= build() },
    async cpu(item) { if (item) direct ??= worker.hashSync(input) },
    async loop(items) { for (const item of items) if (item) updated ??= build() },
    async ordinary(item) { if (item) return build() }
  }
}`
	project := testprogram.New(t, map[string]string{"service.ts": source, "helper.ts": helper})
	reports := map[string]rule.Report{}
	for _, fileName := range []string{"helper.ts", "service.ts"} {
		file := project.File(t, fileName)
		context := &model.PerformanceRuleContext{Context: rule.NewContext(project.Engine.Scan, project.Engine, file, "performance")}
		context.Reporter = func(_ *rule.Context, report rule.Report) {
			owner := tsx.FindAncestor(report.Node, ast.IsFunctionLike)
			reports[declarationName(owner)+"."+report.Node.Text()] = report
		}
		for _, node := range tsx.Preorder(file) {
			if ast.IsCallExpression(node) {
				CheckPasswordHashing(node, context)
			}
		}
	}
	for _, key := range []string{"run.genSaltSync", "run.hashSync", "service.build", "batch.build", "perItem.build",
		"retry.build", "route.build", "cpu.hashSync", "loop.build", "ordinary.build"} {
		report, found := reports[key]
		if !found || (report.ContextualReason != "") != (key == "batch.build") {
			t.Errorf("expected only the captured batch initialization to be contextual, %s found %t reason %q", key, found, report.ContextualReason)
		}
	}
	for _, key := range []string{"run.genSaltSync", "standalone.genSaltSync", "paired.genSaltSync"} {
		setup := reports[key].Message
		if !strings.Contains(setup, "setup") || strings.Contains(setup, bcryptCost) || !strings.Contains(setup, "await worker.genSalt(") {
			t.Errorf("incorrect setup advice for %s: %s", key, setup)
		}
	}
	for _, key := range []string{"run.hashSync", "paired.hashSync", "check.compareSync"} {
		if !strings.Contains(reports[key].Message, bcryptCost) {
			t.Errorf("lost advice for %s on the request path", key)
		}
	}
	for _, key := range []string{"create.dispatch", "compare.dispatch"} {
		report := reports[key]
		if report.ContextualReason != "" || !strings.Contains(report.Message, "hashSync") || !strings.Contains(report.Message, "compareSync") ||
			!strings.Contains(report.Message, "matches") || !strings.Contains(report.Message, "build") || strings.Contains(report.Message, "genSaltSync") {
			t.Errorf("%s should identify both possible blocking paths without hiding them: %s", key, report.Message)
		}
	}
	if report := reports["direct.single"]; report.ContextualReason != "" || !strings.Contains(report.Message, "compareSync") || strings.Contains(report.Message, "hashSync") {
		t.Errorf("expected just the one reachable operation: %s", report.Message)
	}
	for _, report := range []rule.Report{reports["service.build"], reports["batch.build"]} {
		if !strings.Contains(report.Message, "runs only when") || strings.Contains(report.Message, "request") || !strings.Contains(report.Message, "hashSync") {
			t.Errorf("expected conditional advice for reached CPU work: %s", report.Message)
		}
	}
}
