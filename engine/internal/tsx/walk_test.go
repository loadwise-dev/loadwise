package tsx

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// ForEachDescendant walks with its own visitor, which has to leave out and look through the same synthesized nodes
// as ForEachChild does.
func TestForEachDescendantVisitsWhatForEachChildDoes(t *testing.T) {
	source := `/** @typedef {{ id: string }} Item */
/** @param {Item[]} items @returns {string[]} */
export function ids(items) {
	const first = /** @type {string} */ (/** @type {unknown} */ (items[0]));
	const checked = /** @satisfies {Item} */ ({ id: first });
	/** @private */
	class Box { /** @type {number} */ size = 0 }
	return [first, checked.id, new Box().size];
}
`
	for _, name := range []string{"/project/walk.js", "/project/walk.ts"} {
		file := parseForTest(name, source)
		var recursive []*ast.Node
		var walk func(node *ast.Node)
		walk = func(node *ast.Node) {
			recursive = append(recursive, node)
			ForEachChild(node, walk)
		}
		walk(file.AsNode())
		descendants := collectNodes(file)
		if !slices.Equal(descendants, recursive) {
			t.Fatalf("%s: ForEachDescendant visited %d nodes, ForEachChild %d", name, len(descendants), len(recursive))
		}
		for _, node := range descendants {
			if IsReparsed(node) || IsReparsedCast(node) {
				t.Fatalf("%s: visited a synthesized node of kind %v", name, node.Kind)
			}
		}
	}
}
