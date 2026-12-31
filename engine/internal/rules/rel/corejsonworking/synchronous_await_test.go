package corejsonworking

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

// A declared type alone is not a promise: the body behind it may be synchronous.
func TestAsyncExecutorSynchronousLocal(t *testing.T) {
	source := `import { useCallback } from "react";
type Listener = () => any;
declare const library: { count(): number; subscribe(): Promise<void> };
const log: Listener = () => {};
export const local = () => new Promise<void>(async (resolve) => { await log(); resolve() });
export const plain = () => new Promise<void>(async (resolve) => { await library.count(); resolve() });
export const remote = () => new Promise<void>(async (resolve) => { await library.subscribe(); resolve() });
export function useSave() {
  const save = useCallback(() => { library.subscribe(); }, []);
  return () => new Promise<void>(async (resolve) => { await save(); resolve() });
}`
	project := testprogram.New(t, map[string]string{"service.ts": source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, "service.ts"), "rel")
	var confirmed []int
	for _, finding := range CheckPromiseUsage(context, "service.ts", true) {
		if finding.String("confidenceReason") == evidence.StrandedExecutor {
			confirmed = append(confirmed, finding.Line())
		}
	}
	if want := []int{7}; !slices.Equal(confirmed, want) {
		t.Errorf("confirmed lines %v, want %v", confirmed, want)
	}
}
