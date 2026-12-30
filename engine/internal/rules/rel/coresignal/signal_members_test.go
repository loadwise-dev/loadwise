package coresignal

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func TestStaticSignalMembers(t *testing.T) {
	const filename = "state.ts"
	project := testprogram.New(t, map[string]string{
		"node_modules/@angular/core/index.d.ts": `export declare function signal<T>(initial: T): {
  (): T; set(value: T): void; update(transform: (value: T) => T): void;
};`,
		filename: `import { signal } from "@angular/core";
import { createSignal } from "solid-js";
import { state } from "lit/decorators.js";
const items = signal([1]);
function mutates() { items()["push"](2) }
function notifies() { items().push(2); items["set"]([...items()]) }
function retains() { items()["push"](2); items["set"](items()) }
function updates() { items["update"](list => { list["push"](2); return list }) }
function replaces() { items["update"](list => { list.push(2); return [...list] }) }
function unknown(key: string) { items()[key](2) }
function unknownNotification(key: string) { items().push(2); items[key]([...items()]) }
function optional() { items()?.["push"]?.(2) }
const [tags, setTags] = createSignal([1]);
function appends() { (tags()["push"])(2) }
function refreshes() { tags()["push"](2); setTags([...tags()]) }
class Panel {
  @state() rows = [1];
  append() { this.rows["push"](2) }
  refresh() { this.rows.push(2); this["requestUpdate"]() }
}
const other = signal({push(value: number) {}});
function custom() { other()["push"](2) }
`,
	})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, filename), "rel")
	var lines []int
	for _, finding := range CheckSignalMutations(context, filename) {
		lines = append(lines, finding.Line())
	}
	if want := []int{5, 7, 8, 11, 12, 14, 18}; !slices.Equal(lines, want) {
		t.Errorf("reported lines = %v, want %v", lines, want)
	}
}
