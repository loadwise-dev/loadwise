package asyncasync

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRejectionCallbackContainsAwaitedChain(t *testing.T) {
	project := testprogram.New(t, map[string]string{"load.ts": `
declare function load(): Promise<string>; declare function send(value: string): void; declare const emitter: { on(name: string, run: () => void): void };
emitter.on("a", async () => { send(await load().then((value) => value, () => "x")) })
emitter.on("b", async () => { send(await load().catch(() => "x").finally(() => send("done"))) })
emitter.on("c", async () => { await load().then(send, console.error) })
emitter.on("d", async () => { await load().then(async () => { await load() }, console.error) })
emitter.on("e", async () => { await load().finally(() => send("done")) })
`})
	file := project.File(t, "load.ts")
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
	var got []int
	context.Reporter = func(_ *rule.Context, report rule.Report) {
		line := 0
		for _, character := range file.Text()[:report.Node.Pos()+1] {
			if character == '\n' {
				line++
			}
		}
		got = append(got, line+1)
	}
	for _, node := range tsx.Preorder(file) {
		if ast.IsCallExpression(node) {
			Check(node, context)
		}
	}
	if want := []int{6, 7}; !slices.Equal(got, want) {
		t.Errorf("reported lines = %v, want %v", got, want)
	}
}
