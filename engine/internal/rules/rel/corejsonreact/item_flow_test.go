package corejsonreact

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const tags = `const tags = (names: any) => names.map((name: string) => <><b>{name}</b></>);
`

func TestListKeysFollowArraysThroughConsumers(t *testing.T) {
	for _, example := range []struct {
		name, source string
		contextual   bool
	}{
		{"helper read twice", tags + `export function Bar({names}: any) {
  const made = tags(names);
  return <ul data-n={made.length}>{made.map((tag, i) => <li key={i}><Chip label={tag} /></li>)}
    {[1, 2].map(row => made.map((tag, i) => <li key={row + i}>{tag}</li>))}</ul>;
}`, true},
		{"one consumer renders the array", tags + `export function Bar({names}: any) {
  const made = tags(names);
  return <ul>{made.map((tag, i) => <li key={i}>{tag}</li>)}{made}</ul>;
}`, false},
		{"array passed to unknown code", tags + `export function Bar({names}: any) { publish(tags(names)); return null; }`, false},
		{"exported helper", `export ` + tags + `export function Bar({names}: any) { return <ul>{tags(names).map((tag, i) => <li key={i}>{tag}</li>)}</ul>; }`, false},
		{"binding that names itself", tags + `export function Bar({names}: any) { const made = tags(names) || made; return <ul>{made}</ul>; }`, false},
		{"bindings that fall back to each other", tags + `export function Bar({names}: any) {
  const made = tags(names);
  const first = second || made;
  const second = first || made;
  return <ul>{first.map((tag, i) => <li key={i}>{tag}</li>)}</ul>;
}`, true},
		{"many bindings read twice", tags + `export function Bar({names}: any) {
  const made0 = tags(names);
  ` + repeatedFallbacks(40) + `
  return <ul>{made40.map((tag, i) => <li key={i}>{tag}</li>)}</ul>;
}`, true},
		{"wrapper without a key", tags + `export function Bar({names}: any) { return <ul>{tags(names).map(tag => <li><Chip label={tag} /></li>)}</ul>; }`, false},
		{"member component with keyed fragments", `import {Fragment} from 'react';
const List = ({rows}: any) => <ul>{rows.map((row: any, i: number) => <Fragment key={i}>{row}</Fragment>)}</ul>;
const Menu = {Sub: List} as const;
export const Bar = ({names}: any) => <Menu.Sub rows={names.map((name: string) => <b>{name}</b>)} />;`, true},
		{"never checked default", `export const Bar = ({kinds}: any) => kinds.map((kind: never) => {
  switch (kind) {
    default:
      const unreachable: never = kind;
      return <></>;
  }
});`, true},
		{"plain fallback", `export const Bar = ({kinds}: any) => kinds.map((kind: string) => { const label: string = kind; return <p>{label}</p>; });`, false},
	} {
		var flags []bool
		for _, finding := range checkReactBugs(reactTestContext(t, "/bar.tsx", example.source), "bar.tsx", "") {
			if finding.RuleID() == "react-list-missing-key" {
				flags = append(flags, finding.String("contextualReason") != "")
			}
		}
		if len(flags) == 0 || slices.Contains(flags, !example.contextual) {
			t.Errorf("%s: got contextual flags %v, want %v", example.name, flags, example.contextual)
		}
	}
}

// repeatedFallbacks declares made1 to the last binding, each reading the one before it twice.
func repeatedFallbacks(count int) string {
	var source strings.Builder
	for index := range count {
		fmt.Fprintf(&source, "const made%d = made%d || made%d;\n", index+1, index, index)
	}
	return source.String()
}
