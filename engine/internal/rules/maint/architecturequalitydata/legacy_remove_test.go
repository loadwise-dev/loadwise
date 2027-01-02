package architecturequalitydata

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestRecursiveRemovePromiseBindings(t *testing.T) {
	const namespace = "import * as files from 'node:fs/promises'; "
	const bracket = "files['rmdir'](path, {recursive:true});"
	for _, test := range []struct {
		source string
		want   int
	}{
		{namespace + "files.rmdir(path, {recursive:true});", 1},
		{namespace + bracket, 1},
		{"const files = require('fs')['promises']; " + bracket, 1},
		{"require('node:fs')['promises']?.['rmdir'](path, {recursive:true});", 1},
		{"require('fs').promises['rmdir'](path, {recursive:true});", 1},
		{namespace + "files['rmdir'](path, {recursive:false});", 0},
		{namespace + "const key = pick('rmdir'); files[key](path, {recursive:true});", 0},
		{"require('fs')[key]['rmdir'](path, {recursive:true});", 0},
		{"import * as files from './adapter'; " + bracket, 0},
		{namespace + "function clean(files) {" + bracket + "}", 0},
		{"function clean(require) { require('fs/promises')['rmdir'](path, {recursive:true}); }", 0},
		{namespace + "require('fs')['promises']['rmdir'] = custom; " + bracket, 0},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, test.source, core.ScriptKindTS)
		if got := len(CheckDeprecatedApis(source, "a.ts")); got != test.want {
			t.Errorf("%s: got %d findings, want %d", test.source, got, test.want)
		}
	}
}

func TestLegacyRecursiveRemove(t *testing.T) {
	const remove = "files.rmSync(path, {recursive:true});"
	const old = "files.rmdirSync(path, {recursive:true});"
	const bracket = "files?.['rmdirSync'](path, {recursive:true});"
	for _, test := range []struct {
		body string
		want int
	}{
		{"if (files.rm) {" + remove + "return;}" + old, 0},
		{"if (files.rmSync) {" + remove + "return;}" + old, 0},
		{"if (files.rm) {" + remove + "}" + old, 1},
		{"if (other.rm) {" + remove + "return;}" + old, 1},
		{"if (files.rm) {other.rmSync(path, {recursive:true});return;}" + old, 1},
		{"if (files.rm) {files.rmSync(another, {recursive:true});return;}" + old, 1},
		{"if (files.rm) {return;}" + old, 1},
		{bracket, 1},
		{"files['rmdirSync'](path, {recursive:true});", 1},
		{"files['rmdirSync'](path, {recursive:false});", 0},
		{"const method = pick('rmdirSync'); files[method](path, {recursive:true});", 0},
		{"if (files.rmSync) {" + remove + "return;}" + bracket, 0},
		{"if (files['rm']) {files['rmSync'](path, {recursive:true});return;}" + bracket, 0},
		{"if (other['rmSync']) {" + remove + "return;}" + bracket, 1},
		{"files['rmdirSync'] = custom;" + bracket, 0},
		{"const alias = require('node:fs'); alias.rmdirSync = custom;" + bracket, 0},
		{"function nested(files) {" + bracket + "}", 0},
		{old, 1},
	} {
		text := "const files = require('fs'); function clean(path) {" + test.body + "}"
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/p/a.ts", Path: tspath.Path("/p/a.ts")}, text, core.ScriptKindTS)
		if got := len(CheckDeprecatedApis(source, "a.ts")); got != test.want {
			t.Errorf("%s: got %d findings, want %d", test.body, got, test.want)
		}
	}
}
