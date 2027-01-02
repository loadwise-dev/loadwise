package source_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestReducePushRequiresPrivateAccumulator(t *testing.T) {
	for _, sample := range []struct {
		name, callback string
		offer          bool
	}{
		{"direct escape", `(acc, item) => { history.push(acc); return [...acc, item]; }`, false},
		{"captured alias", `(acc, item) => { const save = () => history.push(acc); save(); return [...acc, item]; }`, false},
		{"implicit argument", `function (acc, item) { history.push(arguments[0]); return [...acc, item]; }`, false},
		{"mutated argument", `function (acc, item) { arguments[0].push(item); return [...acc, item]; }`, false},
		{"parameter default", `(acc, item = acc) => [...acc, item]`, false},
		{"dynamic reference", `(acc, item) => { eval("history.push(acc)"); return [...acc, item]; }`, false},
		{"external reset", `(acc, item) => { if (item === null) return shared; return [...acc, item]; }`, false},
		{"plain arrow", `(acc, item) => [...acc, item]`, true},
		{"regular function", `function (acc, item) { return [...acc, item]; }`, true},
		{"independent default", `(acc, item = 0) => [...acc, item]`, true},
		{"nested return", `(acc, item) => { function read() { return item; } return [...acc, read()]; }`, true},
	} {
		t.Run(sample.name, func(t *testing.T) {
			text := `export function collect(items: unknown[], shared: unknown[], history: unknown[][]) {
  return items.reduce<unknown[]>(` + sample.callback + `, []);
}`
			project := sourcetest.NewProject(t, source.Builders(), map[string]string{"a.ts": text})
			result := project.Build(t, "reduce-copy-accumulator", "a.ts", "...acc")
			if (result != nil) != sample.offer {
				t.Fatalf("offered=%t, want %t", result != nil, sample.offer)
			}
			if result != nil && !strings.Contains(sitefix.ApplyEdits(text, result.Edits), "acc.push(") {
				t.Error("expected an in-place append")
			}
		})
	}
}

func TestFixesLeaveClosureMutationAndReadonlyAccumulatorsAlone(t *testing.T) {
	cases := []struct{ rule, marker, text string }{
		{"array-repeated-membership", "includes(item)", `export function collect(seen: string[], items: string[]) {
  const add = (value: string) => seen.push(value);
  for (const item of items) {
    if (!seen.includes(item)) add(item);
  }
}
`},
		{"array-repeated-membership", "includes(item)", `export function collect(store: { list: string[]; add(value: string): void }, items: string[]) {
  const list = store.list;
  for (const item of items) {
    if (!list.includes(item)) store.add(item);
  }
}
`},
		{"array-repeated-membership", "includes(item)", `export function collect(store: { list: string[]; add(value: string): void }, items: string[]) {
  const { list } = store;
  for (const item of items) {
    if (!list.includes(item)) store.add(item);
  }
}
`},
		{"loop-copy-accumulator", "[...out", `export function collect(items: number[]) {
  let out: readonly number[] = [];
  for (const item of items) out = [...out, item];
  return out;
}
`},
		{"loop-copy-accumulator", "[...out", `type Names = ReadonlyArray<string>;
export function collect(items: string[]) {
  let out: Names = [];
  for (const item of items) out = [...out, item];
  return out;
}
`},
		{"loop-copy-accumulator", "{ ...out", `export function collect(items: string[]) {
  let out: Readonly<{ last?: string }> = {};
  for (const item of items) out = { ...out, last: item };
  return out;
}
`},
	}
	for _, testCase := range cases {
		project := sourcetest.NewProject(t, source.Builders(), map[string]string{"a.ts": testCase.text})
		if result := project.Build(t, testCase.rule, "a.ts", testCase.marker); result != nil {
			t.Errorf("%s offered %v for:\n%s", testCase.rule, result.Edits, testCase.text)
		}
	}
}

func TestMembershipFixForAnArrayReadFromAnUntouchedObject(t *testing.T) {
	const text = `export function pick(store: { list: string[] }, items: string[]) {
  const list = store.list;
  const found: string[] = [];
  for (const item of items) {
    if (list.includes(item)) found.push(item);
  }
  return found;
}
`
	project := sourcetest.NewProject(t, source.Builders(), map[string]string{"a.ts": text})
	if project.Build(t, "array-repeated-membership", "a.ts", "includes(item)") == nil {
		t.Error("no fix offered")
	}
}
