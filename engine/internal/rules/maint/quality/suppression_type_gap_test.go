package quality

import "testing"

func TestTypeGapExplainsSuppression(t *testing.T) {
	const call = "// @ts-ignore\nconst adapter = getOwner(this);"
	expectHygieneLines(t, "ts-suppression-without-reason", map[string][]int{
		"// The framework currently lacks types for getOwner\n" + call:                           {},
		"// props not in the interface, but it works\n" + call:                                   {},
		"// Remove this ignore once the library is updated\n" + call:                             {},
		"// This undocumented flag keeps the owner editable\n" + call:                            {},
		"// @ts-ignore\nrender(value); // TODO: resolve ts-ignore":                               {1},
		"// Look up the adapter\n" + call:                                                        {2},
		"// Keep the owner's private notes\n" + call:                                             {2},
		"// @ts-ignore\nrender(\n  // incorrect typings: children is a list\n  children);":       {},
		"// @ts-ignore\nrender(value); // incorrect typings in the library":                      {},
		"// @ts-ignore\nrender(\n  // the first child\n  children);":                             {1},
		"// @ts-ignore\nrender(value);\n// incorrect typings here\nother(value);":                {1},
		"// @ts-ignore\nrender(\n  one,\n  two,\n  three,\n  // incorrect typings\n  children);": {1},
	})
}
