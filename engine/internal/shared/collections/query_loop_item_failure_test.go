package collections_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestACatchThatAlwaysThrowsDoesNotIsolateAnItem(t *testing.T) {
	const helpers = `
export function never(error: unknown): never { throw error; }
export function rethrow(error: unknown) { if (error) { throw error; } throw new Error("x"); }
export function maybe(error: unknown) { if (error) { throw error; } }
export function sometimes(error: any) { switch (error.code) { case 1: return; } throw error; }
export async function later(error: unknown) { throw error; }
export const arrow = (error: unknown) => { throw error; };`
	for handler, isolates := range map[string]bool{
		`never(error);`:           false,
		`rethrow(error);`:         false,
		`arrow(error);`:           false,
		`await later(error);`:     false,
		`later(error);`:           true,
		`maybe(error);`:           true,
		`sometimes(error);`:       true,
		`console.log(error);`:     true,
		`missing(error);`:         true,
		`if (x) never(error);`:    true,
		`never(error); continue;`: false,
	} {
		project := testprogram.New(t, map[string]string{"helpers.ts": helpers, "loop.ts": `
import { never, rethrow, maybe, sometimes, later, arrow } from "./helpers";
declare const items: string[], x: boolean, load: (item: string) => Promise<void>;
export async function run() { for (const item of items) { try { await load(item); } catch (error) { ` + handler + ` } } }`})
		file := project.File(t, "loop.ts")
		loop := testprogram.Find(file, ast.IsForOfStatement)
		if got := collections.IsolatesEachItem(testprogram.SinkArgument(t, file, "load").Parent, loop, project.Checker); got != isolates {
			t.Errorf("%s: isolates %v, want %v", handler, got, isolates)
		}
	}
}
