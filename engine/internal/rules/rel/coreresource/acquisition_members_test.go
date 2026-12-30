package coreresource

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestAcquisitionStaticMemberRelease(t *testing.T) {
	project := testprogram.New(t, map[string]string{"reader.ts": `import {open} from "node:fs/promises";
import {chromium} from "playwright";
async function direct() { const file = await open("in"); await file["close"]() }
async function guarded() { const file = await open("in"); try { await file.read() } finally { await (file["close"])() } }
async function dynamic(key: string) { const file = await open("in"); await file[key]() }
async function read() { const file = await open("in"); await file["read"]() }
async function streaming() { const file = await open("in"); file["createReadStream"]() }
async function manual() { const file = await open("in"); file["createReadStream"]({autoClose: false}) }
async function conditional(skip: boolean) { const file = await open("in"); try {} finally { if (!skip) await file["close"]() } }
async function unrelated() { const browser = await chromium.launch(); await browser["newPage"]() }
async function browserSession() { const browser = await chromium.launch(); await browser["close"]() }
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "reader.ts"), "rel")
	CheckAcquisitions(context)
	var lines []int
	for _, finding := range context.Findings() {
		lines = append(lines, finding.Line())
	}
	if want := []int{5, 6, 8, 9, 10}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
