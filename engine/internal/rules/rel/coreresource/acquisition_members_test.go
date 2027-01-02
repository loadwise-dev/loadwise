package coreresource

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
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

func TestRejectedFileOperationSkipsOnlyClose(t *testing.T) {
	project := testprogram.New(t, map[string]string{"lock.ts": `import { open } from "node:fs/promises";
async function acquire(path: string) {
  try {
    const lock = await open(path, "wx", 0o600);
    await lock.writeFile(JSON.stringify({ path }));
    await lock.close();
    return true;
  } catch (error) { throw error }
}
async function read() { const file = await open("in"); await file.readFile(); await file.close() }
async function safe() { const file = await open("in"); try { await file.read() } finally { await file.close() } }
async function handled() { const file = await open("in"); await file.read().catch(ignore); await file.close() }
async function delegated() { const file = await open("in"); register(file); await file.read(); await file.close() }
async function alias() { const file = await open("in"); const other = file; await other.read(); await file.close() }
async function mutable() { let file = await open("in"); await file.read(); await file.close() }
async function optional() { const file = await open("in"); await file.read?.(); await file.close() }
async function conditional(ok: boolean) { const file = await open("in"); if (ok) await file.read(); await file.close() }
async function unused() { const file = await open("in"); await file.close() }
async function automatic() { await using file = await open("in"); await file.read(); await file.close() }
async function shadowed(open: any) { const file = await open("in"); await file.read(); await file.close() }
async function protectedWrite(reader: any) {
  const file = await open("out", "wx");
  try { await file.write("data") }
  finally { await reader?.cancel().catch(() => {}); await file.close() }
}
async function caught() {
  const file = await open("out", "wx");
  try { await file.writeFile("data") } catch (error) { await file.close(); throw error }
  await file.close()
}
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "lock.ts"), "rel")
	CheckAcquisitions(context)
	var confirmed []int
	for _, finding := range context.Findings() {
		if finding.String("confidence") != "confirmed" {
			continue
		}
		if finding.RuleID() != "file-handle-not-closed" || evidence.SkippedFileClose == "" ||
			finding.String("confidenceReason") != evidence.SkippedFileClose {
			t.Errorf("unexpected confirmation at line %d", finding.Line())
		}
		confirmed = append(confirmed, finding.Line())
	}
	if !slices.Equal(confirmed, []int{4, 10}) {
		t.Errorf("confirmed file handles = %v", confirmed)
	}
}

func TestFileHandleOwnership(t *testing.T) {
	project := testprogram.New(t, map[string]string{"reader.ts": `import { open } from "node:fs/promises";
async function missedCall() { const file = await open("in"); try { await file.read() } finally { await (file.close) } }
async function discarded() { const file = await open("in"); file["close"]; }
async function ignored() { const file = await open("in"); void file.close }
async function noStream() { const file = await open("in"); file.createReadStream; }
async function returned() { const file = await open("in"); return file.close.bind(file) }
async function passed(register: Function) { const file = await open("in"); register(file.close) }
async function called() { const file = await open("in"); try { await file.read() } finally { await file.close() } }
async function computed() { const file = await open("in"); file.createReadStream({["autoClose"]: false}) }
async function unrelatedKey() { const file = await open("in"); file.createReadStream({autoClose: false, ["start"]: 0}) }
async function afterSpread(options: object) { const file = await open("in"); file.createReadStream({...options, ["autoClose"]: false}) }
async function beforeSpread(options: object) { const file = await open("in"); file.createReadStream({["autoClose"]: false, ...options}) }
async function unknown(key: string) { const file = await open("in"); file.createReadStream({autoClose: false, [key]: true}) }
async function automatic() { const file = await open("in"); file.createReadStream({["autoClose"]: true}) }
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "reader.ts"), "rel")
	CheckAcquisitions(context)
	var lines []int
	for _, finding := range context.Findings() {
		if finding.RuleID() == "file-handle-not-closed" {
			lines = append(lines, finding.Line())
		}
	}
	if want := []int{2, 3, 4, 5, 9, 10, 11}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
