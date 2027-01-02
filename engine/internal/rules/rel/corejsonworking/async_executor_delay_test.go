package corejsonworking

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestAsyncExecutorNumericDelay(t *testing.T) {
	const source = `import { setTimeout as delay } from "node:timers/promises";
declare const raw: string;
declare const work: PromiseLike<number>;
const wait = 2;
new Promise<void>(async done => { await delay(wait); done(); });
new Promise<void>(async done => { await delay(1 + 1); done(); });
new Promise<void>(async done => { const ms = 4; await delay(ms + 1); done(); });
new Promise<void>(async done => { await delay(wait + "1"); done(); });
new Promise<void>(async done => { await delay(raw as unknown as number); done(); });
new Promise<void>(async done => { await delay(wait, undefined, { signal: AbortSignal.abort() }); done(); });
new Promise<void>(async done => { await delay(wait, work); done(); });
new Promise<void>(async done => { const wait = "2" as unknown as number; await delay(wait); done(); });
new Promise<void>(async done => { await delay(later); done(); });
const later = 2;
run();
const pending = 2;
function run() { new Promise<void>(async done => { await delay(pending); done(); }); }
function sleep(ms: number) { return new Promise<void>(async done => { await delay(ms * 1000); done(); }); }
function defaulted(ms: number = "1e3" as unknown as number) { return new Promise<void>(async done => { await delay(ms + 1); done(); }); }
function reassigned(ms: number) { ms = JSON.parse(raw); return new Promise<void>(async done => { await delay(wait + ms); done(); }); }
function nested(ms: number) { return new Promise<void>(async done => { await delay((ms + 1) * 2); done(); }); }
new Promise<void>(async done => { await delay(wait * 1000 + 1); done(); });`
	project := testprogram.New(t, map[string]string{"service.ts": source})
	want := []int{8, 9, 10, 11, 12, 13, 17, 19, 20, 21}
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "service.ts"), "rel")
		context.Scan.ProofOnlyRules = map[string]bool{asyncExecutorRule: proofOnly}
		var confirmed []int
		for _, finding := range CheckPromiseUsage(context, "service.ts", true) {
			if finding.String("confidenceReason") == evidence.StrandedExecutor {
				confirmed = append(confirmed, finding.Line())
			} else if proofOnly {
				t.Errorf("unexpected unproven executor at line %d", finding.Line())
			}
		}
		slices.Sort(confirmed)
		if !slices.Equal(confirmed, want) {
			t.Errorf("proofOnly=%t confirmed %v, want %v", proofOnly, confirmed, want)
		}
	}
}
