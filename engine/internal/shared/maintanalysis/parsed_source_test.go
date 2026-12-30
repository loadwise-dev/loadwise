package maintanalysis

import (
	"reflect"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The expected values below were produced by running the TypeScript functions (dist/lib/maintainability/analysis) on
// the same sources.

func parseSource(source string, fileName string) *ast.SourceFile {
	kind := core.ScriptKindTS
	if strings.HasSuffix(fileName, "x") {
		kind = core.ScriptKindTSX
	}
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + fileName, Path: tspath.Path("/" + fileName)}, source, kind)
}

func firstBody(file *ast.SourceFile) *ast.Node {
	statement := file.Statements.Nodes[0]
	if ast.IsVariableStatement(statement) {
		return statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0].Initializer().Body()
	}
	return statement.Body()
}

const textChoiceAdvisory = "This function returns literal data or static markup, repeatedly selecting text with the same condition."
const patchMappingAdvisory = "Most decisions copy distinct optional fields between the same two objects when the input field is present."

func TestTextChoiceContext(t *testing.T) {
	cases := []struct {
		source string
		want   bool
	}{
		{`function f(k){ const a = 'x'; return k === 'a' ? 'A' : 'B'; }`, false},
		{`function f(k){ return { a: k === 'a' ? 'A' : 'B', b: k === 'a' ? 'C' : 'D', c: k === 'b' ? 'C' : 'D' }; }`, false},
		{`function f(k){ return { a: k === 'a' ? 'A' : 'B', b: k === 'a' ? 'C' : 'D', c: 1 }; }`, true},
		{`function f(k){ const t = k.x; return [k === 'a' ? 'A' : 'B', k === 'a' ? 'C' : 'D', t]; }`, true},
		{`function f(k){ const t = k.x; const s = 'q'; return [k === 'a' ? 'A' : 'B', k === 'a' ? 'C' : 'D', t, s]; }`, true},
		{`function f(k){ const t = k; return <div className="x">{k.a ? 'A' : 'B'}<span>{k.a ? 'C' : 'D'}</span> text {t}</div>; }`, true},
		{`function f(k){ return <><p>{k.a ? 'A' : 'B'}</p><p>{k.a ? 'C' : 'D'}</p><p>{k.a ? 'E' : 'F'}</p></>; }`, false},
		{`const f = (k) => ({ a: (k.a ? 'A' : 'B'), b: k.a ? 'C' : 'D', c: k.a ? 'E' : 'F' });`, false},
	}
	for index, c := range cases {
		body := firstBody(parseSource(c.source, "a.tsx"))
		for _, threshold := range []int{2, 3} {
			got, ok := TextChoiceContext(body, 3, threshold)
			if ok != c.want || (ok && got != textChoiceAdvisory) {
				t.Errorf("case %d threshold %d: got (%q, %v), want %v", index, threshold, got, ok, c.want)
			}
		}
	}
}

func TestPatchMappingContext(t *testing.T) {
	cases := []struct {
		source string
		want   bool
	}{
		{`function f(a,b){ if (a.x !== undefined) b.x = a.x; if (a.y !== undefined) b.y = a.y.trim(); if (a.z !== undefined && a.w !== undefined) { b.z = a.z; b.w = new Date(); } }`, false},
		{`function f(a,b){ if (a.x !== undefined) b.x = a.x; if (a.y !== undefined) b.y = a.y; if (a.z !== undefined) b.z = a.z; }`, true},
		{`function f(a,b){ if (a.x !== undefined) b.x = a.x; if (a.y !== undefined) b.y = a.q; if (c.z !== undefined) b.z = a.z; }`, false},
		{`function f(a,b){ if (a.x !== undefined) b.x = a.x; if (a.x !== undefined) b.x = a.x; if (a.z !== undefined) b.z = a.z; }`, false},
		{`function f(a,b){ if (a.x !== undefined) b.x = a.x ?? null; if (a.y !== undefined) b.y = a.y.toLowerCase(); if (a.z !== undefined) b.z = a.z; }`, false},
	}
	for index, c := range cases {
		body := firstBody(parseSource(c.source, "a.ts"))
		for _, scoreAndThreshold := range [][2]int{{3, 3}, {3, 4}, {2, 2}, {4, 3}} {
			got, ok := PatchMappingContext(body, scoreAndThreshold[0], scoreAndThreshold[1])
			if ok != c.want || (ok && got != patchMappingAdvisory) {
				t.Errorf("case %d %v: got (%q, %v), want %v", index, scoreAndThreshold, got, ok, c.want)
			}
		}
	}
}

func TestLoopGuard(t *testing.T) {
	cases := []struct {
		source string
		want   bool
	}{
		{`for(;;){ if (a) continue; }`, true},
		{`for(;;){ if (a) { continue; } }`, true},
		{`for(;;){ if (a) { continue; } else {} }`, false},
		{`for(;;){ if (a) { continue x; } }`, false},
		{`for(;;){ if (a) { b; continue; } }`, false},
	}
	for _, c := range cases {
		file := parseSource(c.source, "a.ts")
		var ifStatement *ast.Node
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ifStatement == nil && ast.IsIfStatement(node) {
				ifStatement = node
			}
		})
		if LoopGuard(ifStatement, 1) {
			t.Errorf("%s: fewer than two ancestors never guards", c.source)
		}
		if LoopGuard(ifStatement, 2) != c.want || LoopGuard(ifStatement, 3) != c.want {
			t.Errorf("%s: want %v", c.source, c.want)
		}
	}
}

func disabledLinesOf(isDisabled func(line int) bool) []int {
	lines := []int{}
	for line := 0; line <= 12; line++ {
		if isDisabled(line) {
			lines = append(lines, line)
		}
	}
	return lines
}

func TestEslintDisabledLines(t *testing.T) {
	cases := []struct {
		source                string
		wantPlain, wantOxlint []int
	}{
		{"// eslint-disable-next-line no-console\nconsole.log(1);\nconsole.log(2);\n", []int{2}, []int{2}},
		{"/* eslint-disable no-console */\nconsole.log(1);\n/* eslint-enable */\nconsole.log(2);\n", []int{1, 2, 3}, []int{1, 2, 3}},
		{"// eslint-disable no-console\nconsole.log(1);\n", []int{}, []int{}},
		{"/* eslint-disable */\nconsole.log(1);\nfoo(); /* eslint-disable-line no-console, other -- why */\nbar();\n// oxlint-disable-next-line no-console\nbaz();\n",
			[]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}, []int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}},
		{"setup(); // eslint-disable-line no-console\nconsole.log(1);\n/* eslint-disable-next-line other */\nconsole.log(2);\n/* eslint-disable no-console\n*/\nx;\n/* eslint-enable no-console */\ny;\n",
			[]int{1, 5, 6, 7, 8}, []int{1, 5, 6, 7, 8}},
		{"/* oxlint-disable no-console */\r\nx;\r\n/* oxlint-enable */\r\ny;\u2028z;\n/* \u00e9 eslint-disable-line */\nw;", []int{}, []int{1, 2, 3}},
		{"function f() {\n  /* eslint-disable-next-line no-console */\n  console.log(1);\n  // eslint-disable-next-line\n}\n// eslint-disable-next-line no-console\n", []int{3, 5, 7}, []int{3, 5, 7}},
	}
	for index, c := range cases {
		file := parseSource(c.source, "a.ts")
		if got := disabledLinesOf(EslintDisabledLines(file, []string{"no-console"}, false)); !reflect.DeepEqual(got, c.wantPlain) {
			t.Errorf("case %d plain: got %v want %v", index, got, c.wantPlain)
		}
		if got := disabledLinesOf(EslintDisabledLines(file, []string{"no-console"}, true)); !reflect.DeepEqual(got, c.wantOxlint) {
			t.Errorf("case %d oxlint: got %v want %v", index, got, c.wantOxlint)
		}
	}
}

func TestCommentRangesOf(t *testing.T) {
	source := "#!/usr/bin/env node\n// a\n/* b */ x; // c\n/* d */\ny; /* \u00e9 */ /* e */ // f\nfunction g() { // h\n  z; // i\n  /* j */\n}\n// end"
	file := parseSource(source, "a.ts")
	// [pos, end, kind] in UTF-16 units.
	want := [][3]int{{20, 24, 2}, {25, 32, 3}, {36, 40, 2}, {41, 48, 3}, {52, 59, 3}, {60, 67, 3}, {68, 72, 2}, {88, 92, 2}, {98, 102, 2}, {105, 112, 3}, {115, 121, 2}}
	got := [][3]int{}
	for _, commentRange := range CommentRangesOf(file) {
		got = append(got, [3]int{tsx.UTF16Offset(source, commentRange.Pos()), tsx.UTF16Offset(source, commentRange.End()), int(commentRange.Kind)})
	}
	if len(got) != len(want) {
		t.Fatalf("got %v want %v", got, want)
	}
	for index := range want {
		wantKind := ast.KindSingleLineCommentTrivia
		if want[index][2] == 3 {
			wantKind = ast.KindMultiLineCommentTrivia
		}
		if got[index][0] != want[index][0] || got[index][1] != want[index][1] || ast.Kind(got[index][2]) != wantKind {
			t.Errorf("range %d: got %v want %v", index, got[index], want[index])
		}
	}
	if len(CommentRangesOf(parseSource("", "b.ts"))) != 0 {
		t.Error("an empty file has no comments")
	}
}

func TestCommentRangesOfSeesCommentsAheadOfPunctuation(t *testing.T) {
	for source, want := range map[string][]string{
		"type A =\n  | B\n  // before the bar\n  | C;":        {"// before the bar"},
		"call(\n  a\n  // before the bracket\n);":             {"// before the bracket"},
		"const link = 'https://a.example' + `//${b}// text`;": {},
	} {
		got := []string{}
		for _, comment := range CommentRangesOf(parseSource(source, "a.ts")) {
			got = append(got, source[comment.Pos():comment.End()])
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: comments %q, want %q", source, got, want)
		}
	}
}

func TestIsAttributedBundleAndBundledLibrary(t *testing.T) {
	pad := strings.Repeat("\nvar a = 1;", 6000)
	cases := []struct {
		source, file string
		want         bool
	}{
		{"/*!\n * lib v1.2.3\n * Copyright (c) X\n * @license MIT\n * @link https://x.y\n */\n(function(){ module.exports = 1; define.amd; })();" + pad, "src/dist/lib.js", true},
		{"/*!\n * lib v1.2.3\n * Copyright (c) X\n * @license MIT\n * @link https://x.y\n */\n(function(){ module.exports = 1; })();" + pad, "src/dist/lib.js", false},
		{"/**\n * @preserve\n * @author Bob https://bob.org\n */\nvar VERSION: '1.0';" + pad, "public/assets/lib.js", true},
		{"/**\n * @preserve\n * @author Bob https://bob.org\n */\nvar VERSION: '1.0';" + pad, "public/dist/lib.js", false},
		{"// @license\n/* nothing */" + pad, "public/assets/lib.js", false},
		{"/**\n * @preserve \u00e9\n * @author Bob https://bob.org\n */\nvar REVISION : \"2\";" + pad, "public/assets/lib.mjs", true},
	}
	for index, c := range cases {
		if got := IsAttributedBundle(parseSource(c.source, "a.ts"), c.file); got != c.want {
			t.Errorf("bundle case %d: got %v want %v", index, got, c.want)
		}
	}
	bundled := []struct {
		source string
		want   bool
	}{
		{strings.Repeat("x", 200001), true},
		{"/* @license */" + strings.Repeat("x", 50000), true},
		{strings.Repeat("x", 50000) + "@license", false},
		{strings.Repeat("/* @preserve */ \u00e9", 4000), true},
	}
	for index, c := range bundled {
		if got := IsBundledLibrary(parseSource(c.source, "a.ts")); got != c.want {
			t.Errorf("bundled case %d: got %v want %v", index, got, c.want)
		}
	}
}

func TestRequireFactories(t *testing.T) {
	cases := []struct {
		source               string
		plain, never, always []string
		bindings             map[string]bool
	}{
		{"import { createRequire } from 'node:module';\nconst r = createRequire(import.meta.url);\nr('x');",
			[]string{"createRequire"}, []string{"createRequire"}, []string{"createRequire"}, map[string]bool{"r": true}},
		{`import * as nodeModule from 'node:module';
const local = nodeModule['createRequire'](import.meta['url']) as NodeRequire;
const dynamicFactory = nodeModule[key](import.meta.url);
const dynamicBase = nodeModule.createRequire(import.meta[key]);
const otherFile = nodeModule.createRequire('/app/other.mjs');`,
			[]string{"nodeModule.createRequire"}, []string{"nodeModule.createRequire"}, []string{"nodeModule.createRequire"},
			map[string]bool{"local": true, "dynamicFactory": false, "dynamicBase": false, "otherFile": false}},
		{"import mod from 'module';\nimport * as ns from 'node:module';\nimport { createRequire as cr, type Foo } from 'module';\nimport type { createRequire as z } from 'module';\nconst a = mod.createRequire(import.meta.url); const b = ns.createRequire(import.meta.url); const c = cr(import.meta.url);",
			[]string{"mod.createRequire", "ns.createRequire", "cr"}, []string{"mod.createRequire", "ns.createRequire", "cr"}, []string{"mod.createRequire", "ns.createRequire", "cr"},
			map[string]bool{"a": true, "b": true, "c": true}},
		{"const { createRequire } = require('module');\nconst { createRequire: cr2, other } = require('node:module');\nconst m = require('module');\nconst x = require('os');",
			[]string{}, []string{"createRequire", "cr2", "m.createRequire"}, []string{}, map[string]bool{"m": false, "x": false}},
	}
	for index, c := range cases {
		file := parseSource(c.source, "a.ts")
		if got := RequireFactoryNames(file, nil).Values(); !reflect.DeepEqual(got, c.plain) {
			t.Errorf("case %d plain: got %v want %v", index, got, c.plain)
		}
		if got := RequireFactoryNames(file, func(*ast.Node) bool { return false }).Values(); !reflect.DeepEqual(got, c.never) {
			t.Errorf("case %d never shadowed: got %v want %v", index, got, c.never)
		}
		if got := RequireFactoryNames(file, func(*ast.Node) bool { return true }).Values(); !reflect.DeepEqual(got, c.always) {
			t.Errorf("case %d always shadowed: got %v want %v", index, got, c.always)
		}
		bindings := map[string]bool{}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) {
				bindings[node.Name().Text()] = IsFileRequireBinding(node.Name())
			}
		})
		if !reflect.DeepEqual(bindings, c.bindings) {
			t.Errorf("case %d bindings: got %v want %v", index, bindings, c.bindings)
		}
	}
}

func TestJsxFactoryNames(t *testing.T) {
	sources := []string{
		"import React from 'react';\n<div/>",
		"/** @jsx h */\n<div/>",
		"/** @jsxRuntime classic */\n/** @jsxFrag Frag */\n<></>",
		"// @jsx   preact.h\n// @jsxFrag Fragment2\n<></>",
		"// @jsxFrag F\n<></>",
	}
	options := []*core.CompilerOptions{
		{Jsx: core.JsxEmitReactJSX},
		{Jsx: core.JsxEmitReactJSX, JsxFactory: "x.y", JsxFragmentFactory: "Z.q"},
		{Jsx: core.JsxEmitReact},
		{Jsx: core.JsxEmitReact, JsxFactory: "x.y", JsxFragmentFactory: "Z.q"},
		{Jsx: core.JsxEmitPreserve, JsxFactory: "k"},
	}
	want := [][][]string{
		{{}, {}, {"React"}, {"x", "Z"}, {"k"}},
		{{"h"}, {"h"}, {"h"}, {"h", "Z"}, {"h"}},
		{{"React", "Frag"}, {"x", "Frag"}, {"React", "Frag"}, {"x", "Frag"}, {"k", "Frag"}},
		{{"preact", "Fragment2"}, {"preact", "Fragment2"}, {"preact", "Fragment2"}, {"preact", "Fragment2"}, {"preact", "Fragment2"}},
		{{"F"}, {"F"}, {"React", "F"}, {"x", "F"}, {"k", "F"}},
	}
	for sourceIndex, source := range sources {
		file := parseSource(source, "a.tsx")
		for optionIndex, option := range options {
			got := JsxFactoryNames(file, option, true).Values()
			if !reflect.DeepEqual(got, want[sourceIndex][optionIndex]) {
				t.Errorf("source %d options %d: got %v want %v", sourceIndex, optionIndex, got, want[sourceIndex][optionIndex])
			}
		}
	}
}
