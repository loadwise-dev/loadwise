package coresignal

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestLitChangesToFreshValue(t *testing.T) {
	const file = "panel.ts"
	project := testprogram.New(t, map[string]string{file: `import { LitElement } from "lit"; import { state } from "lit/decorators.js";
declare function wait(): Promise<void>;
class Panel extends LitElement {
  @state() private time: { min?: string } = {};
  completed(source: { min?: string }) { this.time = { ...source }; if (source.min) { this.time.min = "a" } }
  shared(source: { min?: string }) { this.time.min = "b" }
  async paused(source: { min?: string }) { this.time = { ...source }; await wait(); this.time.min = "c" }
  branch(source: { min?: string }) { if (source.min) { this.time = { ...source } } this.time.min = "d" }
  async later() { this.time = {}; this.time.min = "e"; await wait() }
  async reassigned() { this.time = {}; await wait(); this.time = {}; this.time.min = "f" }
  async rightSide() { this.time = {}; this.time.min = await Promise.resolve("g") }
  async argument() { this.time = {}; await Promise.resolve(this.time.min = "h") }
  async iterating(source: AsyncIterable<string>) { this.time = {}; for await (const value of source) this.time.min = value }
  async inside(source: AsyncIterable<string>) { for await (const value of source) { this.time = {}; this.time.min = value } }
  *yielded() { this.time = {}; yield 1; this.time.min = "i" }
  *yielding() { this.time = {}; this.time.min = "j"; yield 1 }
  async repeats(source: string[]) { this.time = {}; for (const value of source) { this.time.min = value; await wait() } }
  async repeatedFresh(source: string[]) { for (const value of source) { this.time = {}; this.time.min = value; await wait() } }
  async nested() { this.time = {}; const run = async () => { await wait() }; this.time.min = "k" }
  async alternate(flag: boolean) { this.time = {}; if (flag) { await wait() } else { this.time.min = "l" } }
  async guard(flag: boolean) { this.time = {}; if (flag) { await wait(); return } this.time.min = "m" }
  async ternary(flag: boolean) { this.time = {}; flag ? await wait() : this.time.min = "n" }
  async possible(flag: boolean) { this.time = {}; if (flag) { await wait() } this.time.min = "o" }
}
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
	var lines []int
	for _, finding := range CheckSignalMutations(context, file) {
		lines = append(lines, finding.Line())
	}
	if want := []int{6, 7, 8, 11, 13, 15, 17, 23}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
