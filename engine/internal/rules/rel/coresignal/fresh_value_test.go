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
}
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "rel")
	var lines []int
	for _, finding := range CheckSignalMutations(context, file) {
		lines = append(lines, finding.Line())
	}
	if want := []int{6, 7, 8}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
