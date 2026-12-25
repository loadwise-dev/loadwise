package quality

import "testing"

func TestModuleLoaderCallbacks(t *testing.T) {
	const callback = "function (a, b, c, d, e, f) { return a; }"
	const sevenNames = "['a', 'b', 'c', 'd', 'e', 'f', 'css!page']"
	tests := []struct {
		name, source string
		hidden       bool
	}{
		{"module without a parameter", "define(" + sevenNames + ", " + callback + ");", true},
		{"named module", "define('page', " + sevenNames + ", " + callback + ");", true},
		{"require", "require(" + sevenNames + ", " + callback + ");", true},
		{"requirejs", "requirejs(" + sevenNames + ", " + callback + ");", true},
		{"longer list for another function", "run(" + sevenNames + ", " + callback + ");", false},
		{"loader declared in the file", "function define(names, build) { build(1, 2, 3, 4, 5, 6); }\ndefine(" + sevenNames + ", " + callback + ");", false},
		{"loader imported from another file", "import { define } from './table';\ndefine(" + sevenNames + ", " + callback + ");", false},
		{"loader passed to a wrapper", "(function (define) { define(" + sevenNames + ", " + callback + "); })(window.define);", true},
		{"method named define", "registry.define(" + sevenNames + ", " + callback + ");", false},
		{"entry that is not a name", "define(['a', 'b', 'c', 'd', 'e', 'f', page], " + callback + ");", false},
		{"spread entry", "define(['a', 'b', 'c', 'd', 'e', 'f', ...others], " + callback + ");", false},
		{"more parameters than entries", "define(['a', 'b', 'c', 'd', 'e'], " + callback + ");", false},
		{"function before the last argument", "require(" + sevenNames + ", " + callback + ", failed);", false},
		{"function inside the factory", "define(" + sevenNames + ", function (a) { return " + callback + "; });", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if reason := sizeReason(t, test.source, "src/page.js", "long-parameter-list"); (reason != "") != test.hidden {
				t.Errorf("reason %q, want hidden %v", reason, test.hidden)
			}
		})
	}
}
