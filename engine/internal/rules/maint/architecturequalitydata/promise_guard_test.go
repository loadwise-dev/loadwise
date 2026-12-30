package architecturequalitydata

import "testing"

func TestConditionalPromiseObservation(t *testing.T) {
	const observe = ".then(value => { record(value); return value; })"
	for _, test := range []struct {
		name, body string
		contextual bool
	}{
		{"both paths", "if (result instanceof Promise) { return result" + observe + " } else { record(result); return result; }", true},
		{"rethrows", "if (result instanceof Promise) return result" + observe + ".catch(err => { throw err }); else return result;", true},
		{"other value", "if (other instanceof Promise) return result" + observe + "; else return result;", false},
		{"other fallback", "if (result instanceof Promise) return result" + observe + "; else return null;", false},
		{"two steps", "if (result instanceof Promise) return result" + observe + ".then(map); else return result;", false},
		{"transformation", "if (result instanceof Promise) return result.then(value => { record(value); return map(value); }); else return result;", false},
		{"unguarded", "return result" + observe + ";", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			code := "export async function wrap() { const result = run(); " + test.body + " }"
			reason := contextOfRule(t, nil, "a.ts", code, "then-chain-in-async")
			if (reason != "") != test.contextual {
				t.Fatalf("unexpected context %q", reason)
			}
		})
	}
}
