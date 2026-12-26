package quality

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestComputedStoreParameters(t *testing.T) {
	const inputs = "[books, tags, page, size, order, filters]"
	const callback = "(items, labels, current, limit, sort, criteria) => select(items, criteria)"
	const declaration = "export const result = derive(" + inputs + ", " + callback + ");"
	const imports = "import { computed as derive } from 'nanostores';\n"
	const source = imports + declaration
	files := vfstest.FromMap(map[string]string{"/app/package.json": "{}"}, true)
	for _, test := range []struct {
		name       string
		code       string
		contextual bool
	}{
		{"alias", source, true},
		{"named import", strings.NewReplacer("computed as derive", "computed", "derive(", "computed(").Replace(source), true},
		{"block callback", imports + "const view = derive([books, tags, page, size, order, filters, authors], " +
			"(items, labels, current, limit, sort, criteria, writers) => { return items.slice(0, limit); });", true},
		{"ordinary function", "const select = " + callback, false},
		{"local function", "function derive(inputs, fn) {}\n" + declaration, false},
		{"other package", strings.Replace(source, "nanostores", "helpers", 1), false},
		{"other member", strings.Replace(source, "computed", "map", 1), false},
		{"type import", strings.Replace(source, "import {", "import type {", 1), false},
		{"type-only member", strings.Replace(source, "{ computed", "{ type computed", 1), false},
		{"shadowed binding", imports + "function select(derive) { const result = derive(" + inputs + ", " + callback + "); }", false},
		{"short list", strings.Replace(source, ", filters]", "]", 1), false},
		{"spread list", strings.Replace(source, "filters]", "...filters]", 1), false},
		{"missing store", strings.Replace(source, "filters]", "undefined]", 1), false},
		{"rest parameter", strings.Replace(source, "criteria)", "...criteria)", 1), false},
		{"nested unrelated function", imports + "const store = derive([books], () => " + callback + ");", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			parsed := parseTypeScript(test.code, "/app/store.ts")
			findings := CheckSizeLimits(files, parsed, "store.ts", nil, nil)
			if len(findings) != 1 || findings[0].RuleID() != "long-parameter-list" {
				t.Fatalf("expected a long parameter report, got %v", findings)
			}
			if reason := findings[0].String("contextualReason"); (reason != "") != test.contextual {
				t.Errorf("unexpected callback context %q", reason)
			}
		})
	}
}
