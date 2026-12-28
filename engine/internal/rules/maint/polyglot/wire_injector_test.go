package polyglot

import "testing"

func TestWireInjectorNeedsItsConstraintAndItsCall(t *testing.T) {
	const signature = "(debug bool, server *Server, data *Data, cache *Cache, ui *UI, log Logger) *App {\n"
	const constraint = "//go:build wireinject\n// +build wireinject\n\npackage cmd\n\nfunc start"
	for _, sample := range []struct {
		name, before, after string
		want                bool
	}{
		{"template", constraint, signature + "\tpanic(wire.Build(providers))\n}\n", true},
		{"old constraint", "// +build wireinject\n\npackage cmd\n\nfunc start", signature + "\twire.Build(providers)\n\treturn nil\n}\n", true},
		{"helper in the same file", constraint, signature + "\treturn nil\n}\n\nfunc other() {\n\twire.Build(providers)\n}\n", false},
		{"generated file", "//go:build !wireinject\n\npackage cmd\n\nfunc start", signature + "\twire.Build(providers)\n}\n", false},
	} {
		if got := isWireInjector(sample.before, sample.after); got != sample.want {
			t.Errorf("%s: got %v, want %v", sample.name, got, sample.want)
		}
	}
}
