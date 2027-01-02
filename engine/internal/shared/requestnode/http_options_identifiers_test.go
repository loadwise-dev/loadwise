package requestnode

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func newTestBindingTables() *bindingUseTables {
	return &bindingUseTables{
		identifierNames: map[*ast.SourceFile]map[string][]*ast.Node{},
		declarationUses: map[*ast.SourceFile]map[string]map[int][]*ast.Node{},
	}
}

func TestBindingUsesFirstNameMatchesIndex(t *testing.T) {
	project := testprogram.New(t, map[string]string{
		"main.ts":  `export const options = {}; function nested(options: object) { consume(options); } consume(opt\u0069ons); const other = {}; consume(other);`,
		"extra.ts": "export const options = {}; consume(options);",
	})
	file := project.File(t, "main.ts")
	tables := newTestBindingTables()
	first := usesByPosition(tables, file, "options", project.Checker)
	usesByPosition(tables, file, "options", project.Checker)
	if len(first) != 2 || tables.identifierNames[file] != nil {
		t.Fatal("repeated lookup should resolve two shadowed bindings without a full index")
	}
	if len(usesByPosition(tables, file, "other", project.Checker)) != 1 || tables.identifierNames[file] == nil {
		t.Fatal("second distinct name should build the index")
	}
	indexed := newTestBindingTables()
	usesByPosition(indexed, file, "missing", project.Checker)
	second := usesByPosition(indexed, file, "options", project.Checker)
	if len(second) != len(first) || indexed.identifierNames[file] == nil {
		t.Fatal("an initial miss should also count as a lookup")
	}
	for position, identifiers := range first {
		if len(identifiers) != 2 || !slices.Equal(identifiers, second[position]) {
			t.Fatalf("binding at %d should preserve declaration and use order", position)
		}
	}
	extra := project.File(t, "extra.ts")
	if len(usesByPosition(tables, extra, "options", project.Checker)) != 1 || tables.identifierNames[extra] != nil {
		t.Fatal("lookups must stay local to each file")
	}
}

func BenchmarkRequestBindingUses(b *testing.B) {
	const declarations, lookups = 1000, 32
	var source strings.Builder
	for index := range declarations {
		fmt.Fprintf(&source, "const option%d = { value: %d }; consume(option%d);\n", index, index, index)
	}
	project := testprogram.New(b, map[string]string{"main.ts": source.String()})
	file := project.File(b, "main.ts")
	for _, distinct := range []int{1, 2, lookups} {
		b.Run(fmt.Sprintf("distinct=%d", distinct), func(b *testing.B) {
			var names [lookups]string
			for index := range names {
				names[index] = fmt.Sprintf("option%d", index%distinct)
			}
			b.ReportAllocs()
			for b.Loop() {
				tables := newTestBindingTables()
				for _, name := range names {
					if len(usesByPosition(tables, file, name, project.Checker)) != 1 {
						b.Fatalf("missing binding for %s", name)
					}
				}
			}
		})
	}
}
