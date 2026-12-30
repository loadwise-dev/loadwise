package coreresource

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestIntervalOwnershipAndBindings(t *testing.T) {
	project := testprogram.New(t, map[string]string{"poll.ts": `import { setInterval as every, clearInterval as stop } from "node:timers";
import { setInterval as ticks } from "node:timers/promises";
const { setInterval: repeat, clearTimeout: cancel } = require("timers");
declare function poll(): void;
function leaked() { every(poll, 50) }
function alsoLeaked() { repeat(poll, 50) }
function iterator() { ticks(50) }
function shadow(every: any) { every(poll, 50) }
function scoped() { using timer = setInterval(poll, 50) }
async function scopedAsync() { await using timer = setInterval(poll, 50) }
function transferred() { return every(poll, 50) }
function deliberate() { const handle = every(poll, 50); handle.unref() }
function cleanup(owner: any) { owner.timer = setInterval(poll, 50); stop(owner.timer) }
function cancelTimer(owner: any) { owner.timer = setInterval(poll, 50); cancel(owner.timer) }
function unrelated(owner: any) { function clearInterval(value: any) {} owner.timer = setInterval(poll, 50); clearInterval(owner.timer) }
function globalTimer(owner: any) { owner.timer = globalThis.setInterval(poll, 50); globalThis.clearInterval(owner.timer) }
function localModule(require: any) { const timers = require("timers"); timers.setInterval(poll, 50) }
function globalBracket() { globalThis["setInterval"](poll, 50) }
function shadowedBracket(globalThis: any) { globalThis["setInterval"](poll, 50) }
function bracketCleanup(owner: any) { owner.timer = setInterval(poll, 50); globalThis["clearInterval"](owner.timer) }
function bracketTimeout(owner: any) { owner.timer = setInterval(poll, 50); globalThis["clearTimeout"](owner.timer) }
function bracketUnref(owner: any) { owner.timer = setInterval(poll, 50); owner.timer["unref"]() }
function shadowedCleanup(owner: any, globalThis: any) { owner.timer = setInterval(poll, 50); globalThis["clearInterval"](owner.timer) }
function dynamicMethod(method: any) { globalThis[method](poll, 50) }
import * as timers from "node:timers";
function importedBracket() { timers["setInterval"](poll, 50) }
function importedCleanup(owner: any) { owner.timer = setInterval(poll, 50); timers["clearInterval"](owner.timer) }
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "poll.ts"), "rel")
	CheckIntervals(context)
	var lines []int
	for _, finding := range context.Findings() {
		lines = append(lines, finding.Line())
	}
	if want := []int{5, 6, 15, 18, 23, 26}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}

func TestAcquisitionUsesTheActualModuleLoader(t *testing.T) {
	project := testprogram.New(t, map[string]string{"reader.ts": `const { open: read } = require("node:fs/promises");
async function leak() { const file = await read("input") }
async function local(require: any) { const { open } = require("node:fs/promises"); const file = await open("input") }
async function mock(require: any) { const fs = require("node:fs/promises"); const file = await fs.open("input") }
async function scoped() { await using file = await read("input") }
import * as fs from "node:fs/promises";
import { chromium } from "playwright";
async function bracketFile() { const file = await fs["open"]("input") }
async function bracketBrowser() { const browser = await chromium["launch"]() }
async function cleaned() { const file = await fs["open"]("input"); await file.close() }
async function dynamic(method: any) { const file = await fs[method]("input") }
async function shadowed(fs: any) { const file = await fs["open"]("input") }
async function callback() { const fs = require("node:fs"); const file = await fs["open"]("input") }
async function nested() { const fs = require("node:fs"); const file = await fs["promises"]["open"]("input") }
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "reader.ts"), "rel")
	CheckAcquisitions(context)
	var lines []int
	for _, finding := range context.Findings() {
		lines = append(lines, finding.Line())
	}
	if want := []int{2, 8, 9, 14}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
