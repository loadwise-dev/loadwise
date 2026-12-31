package coreuncaught

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestUncaughtHandlerThatExitsInHelper(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.ts": `declare const app: any, log: any;
process.on("uncaughtException", (error: Error) => { leave(error) });
process.on("uncaughtException", (error: Error) => { record(error) });
process.on("uncaughtException", (error: Error) => { append(error) });
function append(error: Error) { log.write(error); log.close() }
function leave(error: Error) { log(error); Promise.resolve().finally(() => app.exit(1)) }
function record(error: Error) { log(error) }
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "main.ts"), "rel")
	CheckUncaughtException(context)
	var lines []int
	for _, finding := range context.Findings() {
		lines = append(lines, finding.Line())
	}
	if want := []int{3, 4}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func TestUncaughtExitMustRunInTheRegisteredCallback(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.ts": `function record(task: unknown) { console.log(typeof task) }
process.on("uncaughtException", () => { setTimeout(record, 5, () => process.exit(1)) });
process.on("uncaughtException", () => { process.nextTick(record, (() => process.exit(1))) });
process.on("uncaughtException", () => { setTimeout(() => process.exit(1), 5) });
process.on("uncaughtException", () => { new Promise((() => { throw Error("failed") })) });
process.on("uncaughtException", () => { setImmediate((() => process.exit(1)) as () => void) });
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "main.ts"), "rel")
	CheckUncaughtException(context)
	var lines []int
	for _, finding := range context.Findings() {
		lines = append(lines, finding.Line())
	}
	if want := []int{2, 3, 5}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func TestUncaughtHelperThatExitsOnlySometimes(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.ts": `declare const log: any, database: any, tracer: any;
process.on("uncaughtException", (error: Error) => { exitsForOneCode(error) });
process.on("uncaughtException", (error: Error) => { checksArgument(error) });
process.on("uncaughtException", (error: Error) => { exitsWhenLogFails(error) });
process.on("uncaughtException", (error: Error) => { subscribes() });
process.on("uncaughtException", (error: Error) => { flushes() });
process.on("uncaughtException", (error: Error) => { exitsOnce(error) });
process.on("uncaughtException", (error: Error) => { closesFirst() });
function exitsForOneCode(error: any) { log(error); if (error.code === "EADDRINUSE") process.exit(1) }
function checksArgument(error: any) { if (!error) throw new Error("no error"); log(error) }
function exitsWhenLogFails(error: any) { try { log(error) } catch { process.exit(1) } }
function subscribes() { database.onServerExit(log) }
function flushes() { tracer.shutdown() }
let ending = false;
function exitsOnce(error: any) { if (ending) return; ending = true; log(error); process.exit(1) }
async function closesFirst() { try { await database.close() } finally { process.exit(1) } }
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "main.ts"), "rel")
	CheckUncaughtException(context)
	var lines []int
	for _, finding := range context.Findings() {
		lines = append(lines, finding.Line())
	}
	if want := []int{2, 3, 4, 5, 6}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func TestOneLongHandlerRegisteredManyTimes(t *testing.T) {
	const registrations = 3_000
	project := testprogram.New(t, map[string]string{"main.ts": "function report(error: Error) {\n" +
		strings.Repeat("console.error(error.stack);\n", registrations) + "}\n" +
		strings.Repeat("process.on('uncaughtException', report);\n", registrations)})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "main.ts"), "rel")
	jsretest.FinishesSoon(t, func() { CheckUncaughtException(context) })
	if reported := len(context.Findings()); reported != registrations {
		t.Errorf("%d registrations reported, want %d", reported, registrations)
	}
}
