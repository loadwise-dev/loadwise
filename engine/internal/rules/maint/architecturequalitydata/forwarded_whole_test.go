package architecturequalitydata

import "testing"

func TestArgumentsPassedOnWholeAreContextual(t *testing.T) {
	for code, contextual := range map[string]bool{
		"class Panel extends Base { constructor() { super(...arguments); this.open = false; } }":     true,
		"class Panel extends Base { render() { super.render(...arguments); } }":                      true,
		"function bounds() { return clock.bounds(...arguments); }":                                   true,
		"function choose() { return select.choose.apply(select, arguments as any); }":                true,
		"function both() { before(...arguments); return () => after(...arguments); }":                true,
		"function outer() { run(...arguments); return function () { return arguments[0]; }; }":       true,
		"function first() { run(...arguments); return arguments[0]; }":                               false,
		"function count() { return run.apply(null, arguments) || arguments.length; }":                false,
		"function list() { return [].slice.call(arguments); }":                                       false,
		"function copy() { const args = arguments; return run(args); }":                              false,
		"function copy() { const args = [...arguments]; return run(args); }":                         false,
		"function whole() { return run(arguments); }":                                                false,
		"function largest() { return Math.max(...arguments); }":                                      false,
		"function join() { return [].concat.apply([], arguments); }":                                 false,
		"function join() { return Array.prototype.concat.apply([], arguments); }":                    false,
		"function collect() { const values: any[] = []; values.push(...arguments); return values; }": false,
		"function insert() { rows.splice(0, 0, ...arguments); }":                                     false,
	} {
		reason := contextOfRule(t, nil, "a.ts", "export {};\n"+code, "arguments-object")
		if (reason != "") != contextual {
			t.Errorf("%q: reason = %q, want contextual = %v", code, reason, contextual)
		}
	}
}
