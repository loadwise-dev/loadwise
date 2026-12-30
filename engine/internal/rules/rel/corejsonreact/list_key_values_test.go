package corejsonreact

import (
	"slices"
	"testing"
)

func TestListKeysRequirePotentialKeyValue(t *testing.T) {
	for _, test := range []struct {
		name, attributes string
		missing          bool
	}{
		{"undefined", "key={undefined}", true},
		{"cast void", "key={void 0 as any}", true},
		{"literal spread", "{...{name: row.name}}", true},
		{"spread with no key", "{...{...{name: row.name}, id: row.id}}", true},
		{"spread with undefined key", "{...{key: undefined}}", true},
		{"empty spread and void", "{...{}} key={void row}", true},
		{"normal key", "key={row.id}", false},
		{"null is a value", "key={null}", false},
		{"conditional", "key={row.ready ? row.id : undefined}", false},
		{"spread key", "{...{key: row.id}}", false},
		{"spread literal name", "{...{['key']: row.id}}", false},
		{"dynamic computed", "{...{[attribute]: row.id}}", false},
		{"unknown spread", "{...row}", false},
		{"nested unknown spread", "{...{...row}}", false},
		{"getter may add key", "{...{get name() { this.key=row.id; return row.name; }}}", false},
		{"explicit key before override", "key={row.id} {...{key:undefined}}", false},
	} {
		source := "function List(rows: any) { return rows.map(row => <Item " + test.attributes + " />); }"
		got := slices.Contains(reactRuleIDs(t, source), "react-list-missing-key")
		if got != test.missing {
			t.Errorf("%s: got missing=%v, want %v", test.name, got, test.missing)
		}
	}
	const shadow = "function List(rows: any, undefined: string) { return rows.map(row => <Item key={undefined} />); }"
	if slices.Contains(reactRuleIDs(t, shadow), "react-list-missing-key") {
		t.Error("a parameter named undefined supplies a key")
	}
}
