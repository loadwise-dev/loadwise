package request

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestRemixRouteEvidence(t *testing.T) {
	const routePath = "/app/routes/users.ts"
	const ordinaryPath = "/src/users.ts"
	for _, test := range []struct {
		path, source string
		want         bool
	}{
		{ordinaryPath, "import './+types/users'; export function loader() {}", true},
		{ordinaryPath, "import type { Route } from './\\u002btypes/users'; function run() {} export { run as action }", true},
		{ordinaryPath, "import types = require('./+types/users'); export function action() {}", true},
		{ordinaryPath, "const { Route } = require('./+types/users'); export function loader() {}", true},
		{ordinaryPath, "import './+types/users'; function loader() {} export type { loader }", false},
		{ordinaryPath, "import './+Types/users'; export function loader() {}", false},
		{ordinaryPath, "import '@react-router/node'; export function action() {}", false},
		{routePath, "import '@react-router/node'; export function action() {}", true},
		{routePath, "import '@remix-run/deno'; export function loader() {}", true},
		{routePath, "import '@remix-run/deno'; export function Loader() {}", false},
		{routePath, "import './+types'; export function loader() {}", false},
		{routePath, "export function loader() {}\nimport {missing} from ;", false},
		{routePath, "import {data} from 'react-router'; export function loader() { return data({}) }", true},
	} {
		file := parse(test.path, test.source)
		fn := firstOfKind(file, ast.KindFunctionDeclaration, func(*ast.Node) bool { return true })
		if fn == nil {
			t.Fatalf("missing function in %q", test.source)
		}
		if got := isRemixHandler(fn); got != test.want {
			t.Errorf("%s %q: got %t, want %t", test.path, test.source, got, test.want)
		}
	}
}

func TestRemixHandlersShareOnlyFileEvidence(t *testing.T) {
	file := parse("/app/routes/users.ts", `
		import { data } from 'react-router'
		export function loader() { return data({}) }
		export function action() { return {} }
		export function helper() { return data({}) }
	`)
	for _, fn := range tsx.Statements(file.AsNode())[1:] {
		name := fn.Name().Text()
		if got := isRemixHandler(fn); got != (name == "loader") {
			t.Errorf("unexpected result for %s: %t", name, got)
		}
	}
}

// Measure repeated checks on one file before FrameworkHandlerKind caches each answer.
func BenchmarkRemixHelpers(b *testing.B) {
	const helperCount = 32
	for _, imports := range []int{0, 24} {
		b.Run(fmt.Sprintf("%dImports", imports), func(b *testing.B) {
			var source strings.Builder
			for i := 0; i < imports; i++ {
				fmt.Fprintf(&source, "import { name%d, value%d } from 'package%d';\n", i, i, i)
			}
			for i := 0; i < helperCount; i++ {
				fmt.Fprintf(&source, "export function helper%d() {}\n", i)
			}
			file := parse("/src/helpers.ts", source.String())
			helpers := tsx.Statements(file.AsNode())[imports:]
			for b.Loop() {
				for _, helper := range helpers {
					if isRemixHandler(helper) {
						b.Fatal("unexpected route helper")
					}
				}
			}
		})
	}
}
