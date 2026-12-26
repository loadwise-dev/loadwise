package coreboundary

import (
	"maps"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func boundaryContext(source string) *rule.Context {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/boundary.ts", Path: "/boundary.ts"}, source, core.ScriptKindTS)
	return rule.NewContext(&rule.Scan{}, nil, file, "reliability")
}

func boundaryExpression(source string) *ast.Node {
	return boundaryContext(source).File.Statements.Nodes[0].Expression()
}

func TestBoundaryManifestPathExpressions(t *testing.T) {
	const file = "check.js"
	const source = `import { readFileSync } from "node:fs";
		JSON.parse(readFileSync(path.join(root, values.config))).limits.files;
		JSON.parse(readFileSync(values["group"])).packages.length;
		JSON.parse(readFileSync(path.join(root, "package.json"))).dependencies.react;
		JSON.parse(readFileSync(new URL("./package.json", import.meta.url))).scripts.build;`
	project := testprogram.New(t, map[string]string{file: source})
	context := rule.NewContext(project.Engine.Scan, project.Engine, project.File(t, file), "reliability")
	findings := CheckBoundaryAccess(context, file)
	if len(findings) != 2 || findings[0].Line() != 2 || findings[1].Line() != 3 {
		t.Fatalf("expected boundary warnings only for dynamic paths on lines 2 and 3, got %v", findings)
	}
}

func TestDisplayText(t *testing.T) {
	exact := "x['" + strings.Repeat("😀", 27) + "a']"
	for source, want := range map[string]string{
		"req\n  .body\u00a0 ?.user  .name": "req.body?.user.name",
		"items[\t index +\n 1 ]":           "items[ index + 1 ]",
		exact:                              exact,
		exact + ".name":                    exact + "…",
	} {
		if got := displayText(boundaryExpression(source)); got != want {
			t.Errorf("displayText(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestBoundaryAliasesAndChains(t *testing.T) {
	context := boundaryContext(`
        const last = middle.user;
        const middle = first;
        const first = req.body;
        const cycle = other, other = cycle;
        const found = items.findLast(Boolean);
        let mutable = req.params;
        const guarded = first?.user;
        class Controller { handler(@Body() payload: any) {} }
    `)
	want := map[string]bool{"last": true, "middle": true, "first": true, "found": true, "payload": true}
	if names := aliasCandidateNames(context); !maps.Equal(names, want) {
		t.Fatalf("alias closure = %v, want %v", names, want)
	}
	for source, wantRisk := range map[string]bool{
		"first.user.name": true, "first.user.name.extra": false, "first?.user.name": false,
		"unrelated.user.name": false, "req.body.user.name.extra": true, "items.find(Boolean).id": true,
	} {
		if got := mayBeRisky(boundaryExpression(source), context); got != wantRisk {
			t.Errorf("mayBeRisky(%q) = %t", source, got)
		}
	}
	expression := boundaryExpression("req.body.data.user['email']")
	if got := displayText(chainRoot(expression)); got != "req.body" {
		t.Errorf("innermost root = %q", got)
	}
	if got := reportPosition(expression); got != len("req.body.data.user[") {
		t.Errorf("report position = %d", got)
	}
}

func TestBoundaryBodyAndLibrarySyntax(t *testing.T) {
	for source, declared := range map[string]bool{
		"await response.json<Shape>()":   true,
		"await response.json<unknown>()": false,
		"await response.json<any>()":     false,
		"await response.json()":          false,
	} {
		expression := boundaryExpression(source)
		if !isAwaitedJson(expression) || declaresBodyType(expression) != declared {
			t.Errorf("unexpected JSON body classification for %s", source)
		}
	}
	for filename, modern := range map[string]bool{
		`C:\ts\LIB.ESNEXT.FULL.D.TS`: true,
		"/ts/lib.es2021.full.d.ts":   false,
		"lib.es2022.full.d.ts":       true,
		"lib.es2022.error.d.ts":      false,
		"otherlib.es2025.full.d.ts":  false,
	} {
		if got := isModernDefaultLibrary(filename); got != modern {
			t.Errorf("isModernDefaultLibrary(%q) = %t", filename, got)
		}
	}
}

func TestBoundaryFilePatternsAndPosition(t *testing.T) {
	for filename, want := range map[string]bool{"a.config.mts": true, "a.config.jsx": true, "a.config.tsx.bak": false, "a.CONFIG.js": false} {
		if configFile.Test(filename) != want {
			t.Errorf("unexpected config file classification for %q", filename)
		}
	}
	if !importsAxios(boundaryContext("import axios from 'axios'")) || importsAxios(boundaryContext("import client from 'axios-extra'")) {
		t.Error("axios import cache must be per file and match a quoted module name")
	}
	expression := boundaryExpression("req.body['😀']\u2028  .email")
	line, column := tsx.ECMALineAndCharacter(ast.GetSourceFileOfNode(expression), reportPosition(expression))
	if line != 1 || column != 3 {
		t.Errorf("property position = (%d,%d)", line, column)
	}
}
