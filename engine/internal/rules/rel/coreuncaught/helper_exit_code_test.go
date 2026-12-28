package coreuncaught

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestUncaughtHelperThatSetsAStatusOnlySometimes(t *testing.T) {
	project := testprogram.New(t, map[string]string{"main.ts": `declare const log: any;
process.on("uncaughtException", (error: Error) => { sometimes(error) });
process.on("uncaughtException", (error: Error) => { always(error) });
function sometimes(error: any) { log(error); if (error.code === "EADDRINUSE") process.exitCode = 1 }
function always(error: any) { log(error); process.exitCode = 1 }
`})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "main.ts"), "rel")
	CheckUncaughtException(context)
	var lines []int
	for _, finding := range context.Findings() {
		lines = append(lines, finding.Line())
	}
	if want := []int{2}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
