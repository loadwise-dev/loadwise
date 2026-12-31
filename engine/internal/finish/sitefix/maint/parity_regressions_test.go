package maint

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/architecturequalitydata"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func firstOfKind(t *testing.T, source *ast.SourceFile, kind ast.Kind) *ast.Node {
	t.Helper()
	for _, node := range tsx.Preorder(source) {
		if node.Kind == kind {
			return node
		}
	}
	t.Fatalf("no %v in %q", kind, source.Text())
	return nil
}

func TestStrayConsoleProtectsCalleeTriviaAndOptionalCalls(t *testing.T) {
	for _, sample := range []struct {
		callee string
		want   string
	}{
		{"console.log", "logger.info"},
		{"console['error']", "logger.error"},
		{"console /* keep */ .log", ""},
		{"(console.log /* keep */)", ""},
		{"console?.info", ""},
		{"console?.['info']", ""},
		{"console.warn?.", ""},
	} {
		text := "import {logger} from './logger'; " + sample.callee + "(value);"
		source := sitefix.Parse("C:/scratch/worker.ts", text, core.ScriptKindTS)
		call := firstOfKind(t, source, ast.KindCallExpression)
		result := (newRun(nil, Options{})).strayConsole(sitefix.Input{
			Node: call,
			File: &sitefix.File{Text: text, Source: source},
		})
		if sample.want == "" {
			if result != nil {
				t.Errorf("unexpected rewrite for %s", sample.callee)
			}
			continue
		}
		if result == nil || !result.RequiresReview || len(result.Edits) != 1 ||
			result.Edits[0].NewText != sample.want || text[result.Edits[0].Start:result.Edits[0].End] != sample.callee {
			t.Errorf("%s: want a reviewed replacement with %s, got %+v", sample.callee, sample.want, result)
		}
	}
}

func TestHasCommentsSeesTheTokensOfEmptyNodes(t *testing.T) {
	cases := []struct {
		code string
		want bool
	}{
		{"run(() => {\n  // keep me\n});", true},
		{"run({\n  // keep me\n});", true},
		{"run([\n  // keep me\n]);", true},
		{"run(() => {\n});", false},
		{"run('a // b',\n  '/* c */');", false},
		{"run({ // same line\n});", false},
	}
	for _, testCase := range cases {
		source := sitefix.Parse("C:/scratch/comments.ts", testCase.code, core.ScriptKindTS)
		call := firstOfKind(t, source, ast.KindCallExpression)
		if got := hasComments(call); got != testCase.want {
			t.Errorf("hasComments(%q) = %v, want %v", testCase.code, got, testCase.want)
		}
	}
}

func TestParenthesesAroundJSDocCastAreTransparent(t *testing.T) {
	source := sitefix.Parse("C:/scratch/cast.js", "if (/** @type {any} */ (a === b)) run();\n", core.ScriptKindJS)
	condition := firstOfKind(t, source, ast.KindParenthesizedExpression)
	if got := asBoolean(condition, true); got != "a === b" {
		t.Errorf("asBoolean = %q, want the comparison itself", got)
	}

	source = sitefix.Parse("C:/scratch/conditional.js",
		"const state = a ? 'ready' : (/** @satisfies {string} */ (b ? 'ready' : 'pending'));\n", core.ScriptKindJS)
	// The comment keeps the rewrite away; without it the conditional inside the parentheses must be found.
	conditional := firstOfKind(t, source, ast.KindConditionalExpression)
	fallback := withoutParentheses(conditional.AsConditionalExpression().WhenFalse)
	if fallback.Kind != ast.KindConditionalExpression {
		t.Errorf("withoutParentheses stopped at %v", fallback.Kind)
	}
}

func TestBindingNamesSkipArrayHoles(t *testing.T) {
	source := sitefix.Parse("C:/scratch/holes.ts", "const [, second, , ...rest] = values;\n", core.ScriptKindTS)
	if got := blockScopedNames(tsx.Statements(source.AsNode())); !slices.Equal(got, []string{"second", "rest"}) {
		t.Errorf("blockScopedNames = %v, want [second rest]", got)
	}
}

type singleFileLoader struct {
	name string
	file *sitefix.File
}

func (l singleFileLoader) Load(name string) *sitefix.File {
	if name == l.name {
		return l.file
	}
	return nil
}

func deprecatedFix(t *testing.T, code string) string {
	t.Helper()
	const fileName = "C:/scratch/url.js"
	source := sitefix.Parse(fileName, code, core.ScriptKindJS)
	loader := singleFileLoader{name: fileName, file: sitefix.NewFile(fileName, fileName, code, source)}
	before := code[:strings.Index(code, "url.parse('http")]
	finding := jsv.NewObject(
		jsv.Member{Key: "ruleId", Value: "deprecated-node-api"},
		jsv.Member{Key: "file", Value: fileName},
		jsv.Member{Key: "line", Value: float64(strings.Count(before, "\n") + 1)},
		jsv.Member{Key: "column", Value: float64(len(before) - strings.LastIndex(before, "\n"))},
	)
	Attach([]*jsv.Object{finding}, loader, Options{NoComments: true})
	return stringify(finding.Get("fix"))
}

func TestURLParseFixReadsThroughJSDocCasts(t *testing.T) {
	const parse = "const { host } = { host: url.parse('http://example.com/a').host };\n"
	if fix := deprecatedFix(t, "const url = require('url');\n"+parse); !strings.Contains(fix, "new URL(") {
		t.Fatalf("the plain call got no fix: %s", fix)
	}
	replaced := "const url = require('url');\n(/** @type {any} */ (url)).parse = fake;\n"
	if fix := deprecatedFix(t, replaced+parse); fix != "undefined" {
		t.Errorf("a file that replaces url.parse through a cast got a fix: %s", fix)
	}
	deleted := "const url = require('url');\ndelete (/** @type {any} */ (url.parse));\n"
	if fix := deprecatedFix(t, deleted+parse); fix != "undefined" {
		t.Errorf("a file that deletes url.parse through a cast got a fix: %s", fix)
	}
	castRead := "const url = require('url');\nconst host = (/** @type {any} */ (url.parse('http://example.com/a'))).host;\n"
	if fix := deprecatedFix(t, castRead); !strings.Contains(fix, "new URL(") {
		t.Errorf("a read through a cast got no fix: %s", fix)
	}
	satisfies := "/** @satisfies {object} */\nconst url = require('url');\n"
	if fix := deprecatedFix(t, satisfies+parse); !strings.Contains(fix, "new URL(") {
		t.Errorf("a @satisfies require got no fix: %s", fix)
	}
}

func TestBufferFixChecksBindingAndComments(test *testing.T) {
	for _, sample := range []struct {
		code, replacement string
		detected          bool
	}{
		{"new Buffer(4)", "Buffer.alloc", true},
		{"import { Buffer } from 'node:buffer'; Buffer('hello')", "Buffer.from", true},
		{"import { Buffer } from 'buffer'; new Buffer([1, 2])", "Buffer.from", true},
		{"new /* keep this note */ Buffer(4)", "", true},
		{"import { atob as Buffer } from 'node:buffer'; Buffer('YQ==')", "", false},
		{"import { atob as Buffer } from 'buffer'; Buffer('YQ==')", "", false},
	} {
		const name = "bytes.js"
		file := helperFile(name, sample.code)
		detected := architecturequalitydata.CheckDeprecatedApis(file.Source, name)
		if (len(detected) == 1) != sample.detected {
			test.Errorf("%s: detected %d, want a finding = %v", sample.code, len(detected), sample.detected)
		}
		// A stale finding must not allow a rewrite that the detector would now reject.
		offset := strings.LastIndex(sample.code, "new ")
		if offset == -1 {
			offset = strings.LastIndex(sample.code, "Buffer(")
		}
		finding := jsv.NewObject(
			jsv.Member{Key: "ruleId", Value: "deprecated-node-api"},
			jsv.Member{Key: "file", Value: name},
			jsv.Member{Key: "line", Value: float64(1)},
			jsv.Member{Key: "column", Value: float64(offset + 1)},
		)
		Attach([]*jsv.Object{finding}, singleFileLoader{name: name, file: file}, Options{NoComments: true})
		fix := stringify(finding.Get("fix"))
		if sample.replacement == "" && fix != "undefined" || sample.replacement != "" && !strings.Contains(fix, sample.replacement) {
			test.Errorf("%s: unexpected fix %s", sample.code, fix)
		}
	}
}

func TestExportedArrowIgnoresJSDocTypes(t *testing.T) {
	code := "/**\n * @param {string} value\n * @returns {string}\n */\nexport const first = (value) => {\n  return value;\n};\n"
	source := sitefix.Parse("C:/scratch/arrow.js", code, core.ScriptKindJS)
	site := &duplicateSite{source: source, fn: firstOfKind(t, source, ast.KindArrowFunction)}
	if shape, ok := exportedArrow(site); ok {
		t.Errorf("a JavaScript arrow counts as typed: %+v", shape)
	}
}

type linkedFolderFS struct{ strictPosixFS }

func (f *linkedFolderFS) GetAccessibleEntries(string) vfs.Entries {
	return vfs.Entries{Files: []string{"linked.ts", "plain.ts"}, Symlinks: map[string]struct{}{"linked.ts": {}}}
}

func TestFolderFilesLeavesOutLinks(t *testing.T) {
	folderReader := &run{options: Options{FS: &linkedFolderFS{}}}
	if got := folderReader.folderFiles("C:/scratch"); !slices.Equal(got, []string{"plain.ts"}) {
		t.Errorf("folderFiles = %v, want only the regular file", got)
	}
}

func TestLiteralTextReadsJSXText(t *testing.T) {
	source := sitefix.Parse("C:/scratch/view.tsx", "const view = <p>render</p>;\n", core.ScriptKindTSX)
	if got, ok := literalText(firstOfKind(t, source, ast.KindJsxText)); !ok || got != "render" {
		t.Errorf("literalText = %q, %v, want the JSX text", got, ok)
	}
}

func TestSharedImportGoesBelowTheDirective(t *testing.T) {
	shared := sitefix.Parse("C:/scratch/shared.ts", "export function total() {}\n", core.ScriptKindTS)
	text := "'use strict';\nexport const other = 1;\n"
	entry := sitefix.NewFile("copy.ts", "C:/scratch/copy.ts", text, nil)
	imported, ok := newRun(nil, Options{}).importEdit(&duplicateSite{file: "copy.ts", entry: entry, source: entry.Source},
		&functionInFile{fn: firstOfKind(t, shared, ast.KindFunctionDeclaration), source: shared, fileName: "C:/scratch/shared.ts"}, nil)
	if !ok || imported.edit == nil {
		t.Fatalf("no import: %+v", imported)
	}
	if want := len("'use strict';"); imported.edit.Start != want {
		t.Errorf("inserted at %d, want %d", imported.edit.Start, want)
	}
}
