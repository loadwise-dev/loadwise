package corejsonworking

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestSyncWriteBeforeSoleResolve(t *testing.T) {
	const source = `import fs from "fs";
import { writeFileSync as write } from "node:fs";
class Worker {
  append() { const path = "out"; fs.appendFileSync(path, "done"); }
  replace() { write("out", "done"); }
  async detached() { fs.writeFileSync("out", "done"); }
  *lazy() { fs.writeFileSync("out", "done"); }
  guarded() { try { fs.writeFileSync("out", "done"); } catch {} }
  fake(fs: any) { fs.writeFileSync("out", "done"); }
  run(enabled: boolean, fake: any) {
    new Promise<void>(async done => { await Promise.allSettled([]); if (enabled) { this.append(); } done(); });
    new Promise<void>(async done => { await Promise.allSettled([]); this.replace(); done(); });
    new Promise<void>(async done => { await Promise.allSettled([]); if (Worker.enabled) { this.append(); } done(); });
    new Promise<void>(async done => { await Promise.allSettled([]); this.detached(); done(); });
    new Promise<void>(async done => { await Promise.allSettled([]); this.lazy(); done(); });
    new Promise<void>(async done => { await Promise.allSettled([]); this.guarded(); done(); });
    new Promise<void>(async done => { await Promise.allSettled([]); this.fake(fake); done(); });
    new Promise<void>(async done => { await Promise.allSettled([]); try { this.append(); } catch {} done(); });
    new Promise<void>(async done => { if (enabled) done(); await Promise.allSettled([]); this.append(); done(); });
    new Promise<void>(async done => { setTimeout(done, 1); await Promise.allSettled([]); this.append(); done(); });
    new Promise<void>(async done => { await Promise.allSettled([]); done(); this.append(); });
    new Promise<void>(async done => { await Promise.allSettled([]); if (false) this.append(); done(); });
    new Promise<void>(async done => { const disabled = false; await Promise.allSettled([]); if (disabled) this.append(); done(); });
  }
  static enabled = false;
  static enable() { Worker.enabled = true; }
}
class Reassigned {
  append() { fs.appendFileSync("out", "done"); }
  run() {
    new Promise<void>(async done => { await Promise.allSettled([]); this.append = () => {}; this.append(); done(); });
  }
}
class Aliased {
  append() { fs.appendFileSync("out", "done"); }
  run() {
    const worker = this;
    new Promise<void>(async done => { await Promise.allSettled([]); worker["append"] = () => {}; this.append(); done(); });
  }
}`
	project := testprogram.New(t, map[string]string{"service.ts": source})
	for _, proofOnly := range []bool{false, true} {
		context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "service.ts"), "rel")
		context.Scan.ProofOnlyRules = map[string]bool{asyncExecutorRule: proofOnly}
		var confirmed []int
		for _, finding := range CheckPromiseUsage(context, "service.ts", true) {
			if finding.String("confidenceReason") == evidence.StrandedExecutor {
				confirmed = append(confirmed, finding.Line())
				if !strings.Contains(finding.String("message"), "synchronous file write") {
					t.Errorf("unexpected evidence at line %d", finding.Line())
				}
			}
		}
		slices.Sort(confirmed)
		if !slices.Equal(confirmed, []int{11, 12, 13}) {
			t.Errorf("proofOnly=%v: confirmed lines %v, want 11, 12 and 13", proofOnly, confirmed)
		}
	}
}
