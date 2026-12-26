package source_test

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/sourcetest"
)

func TestFixesLeaveClosureMutationAndReadonlyAccumulatorsAlone(t *testing.T) {
	cases := []struct{ rule, marker, text string }{
		{"array-repeated-membership", "includes(item)", `export function collect(seen: string[], items: string[]) {
  const add = (value: string) => seen.push(value);
  for (const item of items) {
    if (!seen.includes(item)) add(item);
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
