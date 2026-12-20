package coreboundary

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func clientEnvSource(source string) *ast.SourceFile {
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app.ts", Path: "/app.ts"}, source, core.ScriptKindTS)
}

func TestExpoReadOrderAndFallbacks(t *testing.T) {
	source := clientEnvSource("import 'expo-router'; env.SECRET = 'test'; env.EXPO_OS; env.EXPO_PUBLIC_MEMBER; env[`UNKNOWN`]; env['FIRST'];" +
		"const { NODE_ENV, EXPO_PUBLIC_VALUE: value, EXPO_ROUTER_ROOT, N = -((1)), F = false, T = null, D = fallback(), 'λ': other, ...rest } = env; env.LAST;")
	if !importsExpoApp(source) || hasUseServerDirective(source) {
		t.Fatal("runtime expo import should select app code")
	}
	reads := collectReads(source, func(node *ast.Node) bool { return ast.IsIdentifier(node) && node.Text() == "env" })
	var names []string
	for _, read := range reads {
		if isUninlinedExpoRead(read) {
			names = append(names, read.name)
		}
	}
	if want := []string{"FIRST", "EXPO_PUBLIC_VALUE", "EXPO_ROUTER_ROOT", "D", "λ", "LAST"}; !slices.Equal(names, want) {
		t.Fatalf("got %q, want %q", names, want)
	}
	server := clientEnvSource("import type { T } from 'expo'; 'use server';")
	if importsExpoApp(server) || !hasUseServerDirective(server) {
		t.Fatal("type-only import or use server directive misclassified")
	}
}

func TestClientEnvConfigOrderAndBounds(t *testing.T) {
	fileSystem := vfstest.FromMap(map[string]string{
		"/app/vite.config.mjs": "",
		"/app/vite.config.ts":  "later",
		"/app/babel.config.ts": strings.Repeat("λ", configLimit/2+1),
		"/app/.babelrc":        "{}",
	}, true)
	if text, found := readConfig(fileSystem, "/app", viteConfigNames); !found || text == nil || *text != "" {
		t.Fatal("empty mjs config should take precedence over ts")
	}
	if text, found := readConfig(fileSystem, "/app", babelConfigNames); !found || text != nil {
		t.Fatal("oversized config must stop fallback")
	}
	if text, found := readConfig(fileSystem, "/missing", viteConfigNames); found || text != nil {
		t.Fatal("missing config should permit fallback")
	}
}

func TestClientEnvPluginAndMessages(t *testing.T) {
	manifest := secexposure.Manifest{
		"babel":           map[string]any{"plugins": []any{"transform-inline-environment-variables"}},
		"devDependencies": map[string]any{"@example/VITE-plugin-add-env": "1.0"},
		"dependencies":    map[string]any{"astro": ""},
	}
	member := &project{directory: "/app", manifest: manifest}
	if !declaresEnvPlugin(manifest) || !declaresAny(manifest, viteEnvFrameworks) || !mayInjectBabelEnv(vfstest.FromMap(map[string]string{}, true), member) {
		t.Fatal("expected plugin, framework and Babel evidence")
	}
	if declaresEnvPlugin(secexposure.Manifest{"peerDependencies": manifest["devDependencies"]}) {
		t.Fatal("peer dependency does not establish env injection")
	}
	for _, test := range []struct{ name, prefix string }{
		{"EXPO_ROUTER_X", "Expo inlines its `EXPO_ROUTER_X`"},
		{"EXPO_PUBLIC_X", "`EXPO_PUBLIC_X` is undefined in production builds"},
		{"EXPO_ROUTER_λ", "`process.env.EXPO_ROUTER_λ` is always undefined"},
	} {
		if message := expoMessage(test.name); !strings.HasPrefix(message, test.prefix) {
			t.Errorf("%s: got %q", test.name, message)
		}
	}
}
