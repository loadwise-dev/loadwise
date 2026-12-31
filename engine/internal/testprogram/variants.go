package testprogram

import (
	"strconv"
	"strings"
	"testing"
)

// IdentifierVariants runs the same assertions on TypeScript fixtures with transparent
// wrappers around each marked identifier use. Keep declarations and bindings in the
// fixture so that an alias and its shadow can have different expected results.
func IdentifierVariants(t *testing.T, name, fixture string, check func(*testing.T, string)) {
	t.Helper()
	const marker = "{{ref}}"
	if !strings.Contains(fixture, marker) {
		t.Fatalf("missing identifier marker %s", marker)
	}
	source := strings.ReplaceAll(fixture, marker, name)
	for _, variant := range []struct{ label, expression string }{
		{"plain", name},
		{"parenthesized", "(" + name + ")"},
		{"assertion", "(" + name + " as typeof " + name + ")"},
		{"satisfies", "(" + name + " satisfies typeof " + name + ")"},
		{"non-null", "(" + name + "!)"},
	} {
		t.Run(variant.label, func(t *testing.T) {
			check(t, strings.ReplaceAll(fixture, marker, variant.expression))
		})
	}
	t.Run("comment", func(t *testing.T) {
		check(t, "// "+strings.ReplaceAll(source, "\n", "\n// ")+"\n"+source)
	})
	t.Run("string", func(t *testing.T) {
		check(t, "void "+strconv.Quote(source)+";\n"+source)
	})
}
