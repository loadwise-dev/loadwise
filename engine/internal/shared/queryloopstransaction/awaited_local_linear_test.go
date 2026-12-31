package queryloopstransaction

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// Each local is followed to its own await, without a walk of the whole function for every one of them.
func TestAwaitedLocalsOfOneLongFunction(t *testing.T) {
	const locals = 20_000
	unit := "{ const pending = write(); later(() => pending); await pending; }\n"
	project := testprogram.New(t, map[string]string{"main.ts": `declare function write(): Promise<void>;
declare function later(callback: () => unknown): void;
export async function run() {
` + strings.Repeat(unit, locals) + "}\n"})
	var awaited int
	jsretest.FinishesSoon(t, func() {
		var visit func(node *ast.Node) bool
		visit = func(node *ast.Node) bool {
			if ast.IsVariableDeclaration(node) {
				consumer := AwaitedWorkConsumer(node.Initializer(), project.Checker, func(*ast.Node) bool { return false }, nil)
				if consumer != nil && ast.IsAwaitExpression(consumer) && consumer.Pos() > node.Pos() && consumer.End() < node.Pos()+len(unit) {
					awaited++
				}
			}
			return node.ForEachChild(visit)
		}
		visit(project.File(t, "main.ts").AsNode())
	})
	if awaited != locals {
		t.Errorf("followed %d locals to their own await, want %d", awaited, locals)
	}
}
