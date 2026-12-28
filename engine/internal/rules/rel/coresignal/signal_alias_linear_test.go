package coresignal

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// Each alias repeats the one before it, so following every occurrence again multiplies the work at every level.
func TestSolidWriteFollowsRepeatedAliasesOnce(t *testing.T) {
	sum := func(name string, count int) string { return strings.Repeat(name+" + ", count-1) + name }
	findings := func(terms int, base string) int {
		const filename = "/effects.ts"
		source := "import { createEffect, createSignal } from 'solid-js';\nconst [count, setCount] = createSignal(0);\n" +
			"createEffect(() => {\n  console.log(count());\n  const first = " + sum(base, terms) + ";\n  const second = " +
			sum("first", terms) + ";\n  const third = " + sum("second", terms) + ";\n  setCount(third + 1);\n});"
		return len(CheckSignalEffects(signalTestContext(t, filename, source), filename))
	}
	if got := findings(80, "count()"); got != 1 {
		t.Errorf("a write that reads the signal through aliases gives %d findings", got)
	}
	jsretest.FinishesSoon(t, func() {
		if got := findings(1000, "1"); got != 0 {
			t.Errorf("aliases of a constant give %d findings", got)
		}
	})
}
