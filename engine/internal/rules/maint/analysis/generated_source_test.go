package analysis

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestGeneratedClientsAndSourceRegions(t *testing.T) {
	const types = "import type { TypedDocumentNode as DocumentNode } from '@graphql-typed-document-node/core';\nexport type Maybe<T> = T | null;\nexport type MakeOptional<T,K extends keyof T> = Omit<T,K>;\nexport type Scalars = {ID: string};\n"
	const document = ` = {"kind":"Document","definitions":[{"kind":"OperationDefinition"}]} as unknown as DocumentNode<Query,Args>;`
	const query = "export const SearchDocument" + document
	const catalog = types + query + "\nexport const LoadDocument" + document
	const banner = "// generated with @example/openapi-react-query-codegen@1.4.2 \n"
	const imports = "import { QueryClient } from '@tanstack/react-query';\nimport { Search } from '../requests/services.gen';\n"
	const regions = "//#region src/first.ts\nfunction first(){return true}\n//#endregion\n//#region src/second.tsx\nvar second=2;\n//#endregion\n"
	const mapping = "//# sourceMappingURL=module.js.map\n"
	const license = "/*\n * A JavaScript implementation of a text formatter\n * Version 2.4a Copyright Example Team\n * Other contributors: A, B\n * Distributed under the BSD License\n * See https://example.org/formatter for details.\n */\n"
	const legacy = "function formatter(){var option=1;return option;}\nexport default function(){return formatter();}"
	for _, sample := range []struct {
		file, text, id string
		line           int
		want           bool
	}{
		{"/module.ts", catalog, "large-module", 1, true},
		{"/module.ts", types + query, "large-module", 1, false},
		{"/module.ts", catalog + "\nexport const local=1;", "large-module", 1, false},
		{"/module.ts", banner + imports, "large-module", 1, true},
		{"/module.ts", imports, "large-module", 1, false},
		{"/module.ts", banner + "export const local=1;", "large-module", 1, false},
		{"/module.js", regions + mapping, "var-declaration", 5, true},
		{"/module.js", regions + mapping + "var local=3;", "var-declaration", 8, false},
		{"/module.js", "const demo=`" + regions + "`;\n" + mapping, "var-declaration", 5, false},
		{"/module.js", regions, "var-declaration", 5, false},
		{"/module.ts", license + legacy, "var-declaration", 8, true},
		{"/module.ts", license + legacy + "\nexport function local(){var data=2}", "var-declaration", 10, false},
		{"/module.ts", "/* Copyright Team. BSD License */\n" + legacy, "var-declaration", 2, false},
	} {
		kind := core.ScriptKindTS
		if sample.file == "/module.js" {
			kind = core.ScriptKindJS
		}
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: sample.file, Path: tspath.Path(sample.file)}, sample.text, kind)
		finding := rule.NewFinding(sample.file, sample.line, 1, sample.id, "")
		other := rule.NewFinding(sample.file, sample.line, 1, "unreachable-code", "")
		ContextualizeEmittedStyle(source, []*rule.Finding{finding, other})
		if (finding.String("contextualReason") != "") != sample.want || other.String("contextualReason") != "" {
			t.Errorf("%.65q: want %s contextual=%v", sample.text, sample.id, sample.want)
		}
	}
}

func TestGraphQLGenerationRequiresDeclarationsAndGeneratedPath(t *testing.T) {
	const schema = "export type Maybe<T> = T | null;\nexport type InputMaybe<T> = Maybe<T>;\n" +
		"export type MakeOptional<T,K extends keyof T> = Omit<T,K>;\nexport type Scalars = { ID: { input: string; output: string; } };\nexport enum State { A, B }"
	const helper = "import {defineTypeFactory, type DefineTypeFactoryInterface} from '@mizdra/graphql-codegen-typescript-fabbrica/helper';\nexport * from '@mizdra/graphql-codegen-typescript-fabbrica/helper';\n"
	const factories = "export const defineItemFactory: DefineTypeFactoryInterface<Item> = defineTypeFactory;\n" +
		"export const defineOrderFactory: DefineTypeFactoryInterface<Order> = defineTypeFactory;"
	const adapter = "\nexport const createItem = () => ({});"
	for _, sample := range []struct {
		file, text string
		want       bool
	}{
		{"/api.generated.ts", schema, true},
		{"/api.generated.ts", helper + factories, true},
		{"/api.generated.ts", schema + adapter, false},
		{"/api.generated.ts", helper + factories + adapter, false},
		{"/api.generated.ts", helper + factories + "\nexport * from './local';", false},
		{"/api.generated.ts", helper + adapter, false},
		{"/api.generated.ts", factories, false},
		{"/api.generated.ts", "export type Maybe<T> = T | null;", false},
		{"/api.ts", schema, false},
		{"/api.ts", helper + factories, false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: sample.file, Path: tspath.Path(sample.file)}, sample.text, core.ScriptKindTS)
		if HasGenerationNotice(source) != sample.want {
			t.Errorf("%s %.45q: want generated=%v", sample.file, sample.text, sample.want)
		}
	}
}

func TestWasmBindgenDeclarationAndRuntimeAgree(t *testing.T) {
	const header = `/* @ts-self-types="./decoder.d.ts" */` + "\n"
	const syncInit = "function initSync(module) { return __wbg_finalize_init(instance,module); }\n"
	const asyncInit = "async function __wbg_init(input) { const url = new URL('decoder_bg.wasm', import.meta.url); await __wbg_load(input,imports); return __wbg_finalize_init(instance,module); }\n"
	const exports = "export { initSync, __wbg_init as default };"
	const module = header + syncInit + asyncInit + exports
	for _, sample := range []struct {
		name, text string
		want       bool
	}{
		{"/decoder.js", module, true},
		{"/local.js", module, false},
		{"/decoder.js", module + "\nexport const local=1;", false},
		{"/decoder.js", header + "export function initSync(){}", false},
		{"/decoder.js", header + syncInit + "async function __wbg_init(){}\n" + exports, false},
		{"/decoder.js", header + "const example = `" + syncInit + asyncInit + exports + "`;", false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: sample.name, Path: tspath.Path(sample.name)}, sample.text, core.ScriptKindJS)
		if HasGenerationNotice(source) != sample.want || GeneratedSource(source, sample.name) != sample.want {
			t.Errorf("%s %.95q: want generated=%v", sample.name, sample.text, sample.want)
		}
	}
}

func TestRollupConstructorDoesNotHideAdapters(t *testing.T) {
	const constructor = "function Library(){ this.items = arguments; }\n"
	const entry = "var Library_1 = Library;\nvar lib = new Library_1();\nexport default lib;\nvar items = lib.items;\n"
	const exported = "export {lib as __moduleExports, items};"
	for input, want := range map[string]bool{
		constructor + entry + exported:                                                  true,
		constructor + entry + "export {other as __moduleExports, items};":               false,
		constructor + entry + exported + "\nexport function local(){return arguments;}": false,
		constructor + entry + "const fixture = '" + exported + "';":                     false,

		constructor + exported: false,
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/lib.js", Path: "/lib.js"}, input, core.ScriptKindJS)
		finding := rule.NewFinding("lib.js", 1, 33, "arguments-object", "")
		ContextualizeEmittedStyle(source, []*rule.Finding{finding})
		if (finding.String("contextualReason") != "") != want {
			t.Errorf("%q: want contextual=%v", input, want)
		}
	}
	mixed := constructor + "function local(){return arguments;}\n" + entry + exported
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/lib.js", Path: "/lib.js"}, mixed, core.ScriptKindJS)
	local := rule.NewFinding("lib.js", 2, 25, "arguments-object", "")
	ContextualizeEmittedStyle(source, []*rule.Finding{local})
	if local.String("contextualReason") != "" {
		t.Error("a local adapter preceding the export bridge must remain visible")
	}
}

func TestAttributedBrowserLibrariesDoNotHideLocalAdapters(t *testing.T) {
	const notice = "/* Plot plugin. Copyright 2020 Example Team. MIT License */\n"
	const plugin = "(function($){$.plot.plugins.push({name: \"views\", version: \"1.0\"});})(jQuery);"
	const version = "/** Copyright 2020 Example Team. MIT license\n * @version 1.2.3\n * @file jquery.views.js\n */\n"
	const loader = "(function(factory){if(define.amd) define(['jquery'],factory); else factory(jQuery);})(function($){ $.fn.Views = Views; });"
	const global = "/*global Util: true */\n/** @namespace Utility */\nvar Util = { BUILD_VERSION: \"1.0.0\" };\n"
	const assignment = "Util.draw = function(){\n // https://github.com/example/drawing-js/issues/12\n return 1; };"
	const adapter = "\nfunction local() {return 1;}"
	for _, sample := range []struct {
		file, text, ruleID string
		line               int
		want               bool
	}{
		{"/jquery.plot.views.js", notice + plugin, "long-parameter-list", 2, true},
		{"/jquery.plot.views.js", notice + plugin + adapter, "long-parameter-list", 3, false},
		{"/jquery.other.js", notice + plugin, "long-parameter-list", 2, false},
		{"/jquery.views.js", version + loader, "deep-control-flow", 5, true},
		{"/jquery.views.js", version + loader + adapter, "deep-control-flow", 6, false},
		{"/jquery.views.js", notice + loader, "deep-control-flow", 2, false},
		{"/drawing.js", notice + global + assignment, "deep-control-flow", 5, true},
		{"/drawing.js", notice + global + assignment + adapter, "deep-control-flow", 8, false},
		{"/drawing.js", notice + global + "Util.draw = function(){return 'https://github.com/example/drawing-js/issues/12';}", "deep-control-flow", 5, false},
		{"/other.js", notice + global + assignment, "deep-control-flow", 5, false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: sample.file, Path: tspath.Path(sample.file)}, sample.text, core.ScriptKindJS)
		finding := rule.NewFinding(sample.file, sample.line, 1, sample.ruleID, "")
		ContextualizeEmittedStyle(source, []*rule.Finding{finding})
		if (finding.String("contextualReason") != "") != sample.want {
			t.Errorf("%s %.95q: want contextual=%v", sample.file, sample.text, sample.want)
		}
	}
}

func TestInjectedScriptOrigins(t *testing.T) {
	const notice = "/*\nMIT License\nCopyright 2019-2022 Jane Developer\n\nPermission is hereby granted, free of charge\n*/\n"
	const entry = "export const injectWidget = () => {\n"
	const issue = "// https://github.com/janedeveloper12/userscripts/issues/7\n"
	const body = "const unused = false; };"
	const guard = "const win = this instanceof Window ? this : window;\nconst key = 'test';\nif (win[key]) throw new Error('userscript already active');\nwin[key] = true;\n"
	for _, sample := range []struct {
		source            string
		unused, duplicate bool
	}{
		{notice + entry + issue + body, true, false},
		{notice + entry + guard + body, false, true},
		{notice + entry + guard + body + "\nexport function local(){}", false, false},
		{notice + "// ==UserScript==\n// @name My app\n// ==/UserScript==\n" + entry + guard + body, false, false},
		{notice + entry + guard + body + "\nexport const injectLocal=()=>{}", false, false},
		{notice + entry + body, false, false},
		{notice + entry + "// https://github.com/team/userscripts/issues/7\n" + body, false, false},
		{notice + entry + "const example = 'https://github.com/janedeveloper12/userscripts/issues/7';" + body, false, false},
		{"// ==UserScript==\n// @name My first party app\n// ==/UserScript==\n" + entry + guard + body, false, false},
		{entry + guard + body, false, false},
	} {
		const file = "/app/scripts/lib/widget.js"
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: file}, sample.source, core.ScriptKindJS)
		finding := rule.NewFinding(file, 1, 1, "unused-local-variable", "")
		ContextualizeEmittedStyle(source, []*rule.Finding{finding})
		if (finding.String("contextualReason") != "") != sample.unused || documentedUpstreamCopy(source) != sample.duplicate {
			t.Errorf("%.180q: want contextual=%v duplicate=%v", sample.source, sample.unused, sample.duplicate)
		}
	}
}

func TestClosureRuntimeOnlyContextualizesBundledStyle(t *testing.T) {
	const runtime = "var $jscomp=$jscomp||{};$jscomp.scope={};"
	const helpers = "$jscomp.getGlobal=function(value){return value};$jscomp.global=$jscomp.getGlobal(this);"
	const implementation = "function draw(a,b,c,d,e,f){return a;return b;}"
	const wrapper = ";(function(){'use strict';"
	const end = "}).call(this);"
	const bundle = wrapper + runtime + helpers + implementation + end
	for _, sample := range []struct {
		text       string
		contextual bool
	}{
		{bundle, true},
		{"(function(){\"use strict\";" + runtime + helpers + implementation + end, true},
		{wrapper + runtime + implementation + end, false},
		{wrapper + "const example = `" + runtime + helpers + "`;" + implementation + end, false},
		{bundle + "\n" + implementation, false},
		{"const fixture = `" + bundle + "`; " + implementation, false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/draw.js", Path: "/draw.js"}, sample.text, core.ScriptKindJS)
		style := rule.NewFinding("draw.js", 1, 1, "long-parameter-list", "")
		dead := rule.NewFinding("draw.js", 1, 1, "unreachable-code", "")
		ContextualizeEmittedStyle(source, []*rule.Finding{style, dead})
		if (style.String("contextualReason") != "") != sample.contextual || dead.String("contextualReason") != "" {
			t.Errorf("%q: style = %q, unreachable = %q", sample.text, style.String("contextualReason"), dead.String("contextualReason"))
		}
	}
	if closureCompilerBundle(parseSource(bundle), bundle) {
		t.Error("a TypeScript implementation must stay visible")
	}
}

func TestExcerptStyleStaysWithinItsFunction(t *testing.T) {
	const first = "export function format() { var item = 1; } "
	const second = "export function local() { var item = 2; }"
	file := parseSource("/** Extracted from https://github.com/example/helpers/blob/main/utils/format.js */\n" + first + second)
	copied := rule.NewFinding("helpers.ts", 2, 28, "var-declaration", "")
	local := rule.NewFinding("helpers.ts", 2, len(first)+27, "var-declaration", "")
	ContextualizeEmittedStyle(file, []*rule.Finding{copied, local})
	if copied.String("contextualReason") == "" || local.String("contextualReason") != "" {
		t.Errorf("copied = %q, local = %q", copied.String("contextualReason"), local.String("contextualReason"))
	}
}

func TestGeneratedNoticeMustBeInALeadingComment(t *testing.T) {
	for text, want := range map[string]bool{
		"// Generated by generator v1.2. Do not edit.":                            true,
		"// Generated reports are regenerated nightly. Do not edit them by hand.": false,
		"// Code generated by compiler. DO NOT EDIT.":                             true,
		"/* auto-generated file, do not edit */":                                  true,
		"// GENERATED CODE -- DO NOT EDIT!":                                       true,
		"const example = '// Code generated by compiler. DO NOT EDIT.';":          false,
		"// Do not edit the generated file next to this source.":                  false,
	} {
		if emittedScript(text) != want {
			t.Errorf("%q emitted = %v, want %v", text, !want, want)
		}
	}
}

func TestGenerationInstructions(t *testing.T) {
	for header, want := range map[string]bool{
		"/**\n * ! Do not edit manually\n * * The file has been auto-generated using ClientTool\n */": true,
		"/** Do not edit manually. Regenerate the example from our docs. */":                          false,
		"/** Do not edit manually. The schema has been auto-generated using ClientTool. */":           false,
		"const notice = 'Do not edit manually. The file has been auto-generated using ClientTool.';":  false,
		"// Note: this file is generated and should not be edited by hand":                            true,
		"/* This file was generated and must not be modified. */":                                     true,
		"// This file is generated only in tests. Do not edit the output.":                            false,
		"// Note: this file is generated by hand":                                                     false,
		"// This file is generated and can be edited":                                                 false,
		"const banner = 'This file is generated and should not be edited';":                           false,
	} {
		if HasGenerationNotice(parseSource(header+"\nexport const option = 1;")) != want {
			t.Errorf("generation warning %q, want %v", header, want)
		}
	}
}

func TestCompiledCommonJSStyle(t *testing.T) {
	const prefix = `"use strict";
/* IMPORT */
Object.defineProperty(exports, "__esModule", { value: true });
exports.run = void 0;
const lib_1 = require("./lib");
`
	const fallback = `function run(options) {
  var _a;
  return (_a = options.value) !== null && _a !== void 0 ? _a : lib_1.value;
}`
	for text, want := range map[string]bool{
		prefix + fallback: true,
		prefix + "function run() { return lib_1.value; }": false,
		fallback: false,
		"const example = `" + prefix + fallback + "`;": false,
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app.js", Path: "/app.js"}, text, core.ScriptKindJS)
		style := rule.NewFinding("app.js", 1, 1, "high-branch-complexity", "")
		other := rule.NewFinding("app.js", 1, 1, "unreachable-code", "")
		ContextualizeEmittedStyle(source, []*rule.Finding{style, other})
		if (style.String("contextualReason") != "") != want || other.String("contextualReason") != "" {
			t.Errorf("%q: want generated style %v", text, want)
		}
	}
}

func TestDocumentedUpstreamDuplicatesPreserveLocalPairs(t *testing.T) {
	const body = `function convert(value) {
		const item = value.trim().toLowerCase();
		if (item.length > 10) return item.slice(0, 10);
		return item + value.trim().toUpperCase();
	}`
	const attribution = `// Taken from:
// https://github.com/example/library/blob/1234567890123456789012345678901234567890/src/convert.ts
/* Copyright (c) Example. Licensed under the MIT License. */
`
	const warning = `// It is recommended not to edit this file as it would be overwritten when updating
// the plugin framework.
`
	for _, sample := range []struct {
		header     string
		copies     int
		contextual bool
	}{
		{attribution, 1, true},
		{warning, 1, true},
		{warning, 2, false},
		{attribution, 2, false},
		{"/** Utility (Custom Build) <https://example.org/>\n * Build: `bundle --format cjs`\n * Copyright Widgets\n * Released under MIT license */\n", 1, true},
		{"/** Utility (Custom Build) <https://example.org/>\n * Copyright Widgets */\n", 1, false},
		{"\"use strict\";\n/* eslint-disable */\n/** This class is auto generated by Mapper.\n * https://example.org\n * Do not edit the class manually. */\n", 1, true},
		{"\"use strict\";\n/** Do not edit the class manually. */\n", 1, false},
		{"const demo=1;\n/** This class is auto generated by Mapper (https://example.org).\n * Do not edit the class manually. */\n", 1, false},
		{"// Taken from: https://github.com/example/library\n", 1, false},
		{"// The database will be overwritten when updating dependencies.\n", 1, false},
		{"const text = `" + attribution + "`;\n", 1, false},
	} {
		index := CreateDuplicateIndexOn(vfstest.FromMap(map[string]string{}, true))
		index.Add(parseSource(sample.header+body), "copy.ts")
		index.Add(parseSource(body), "first.ts")
		index.Add(parseSource("// Independent test oracle\n"+body), "oracle.test.ts")
		if sample.copies == 2 {
			index.Add(parseSource(body), "second.ts")
		}
		findings := index.Findings()
		if len(findings) != 1 || (findings[0].String("contextualReason") != "") != sample.contextual {
			t.Errorf("%.28q beside %d local copies: got %d findings, want one with contextual=%v", sample.header, sample.copies, len(findings), sample.contextual)
		}
	}
}

func TestWasmBindgenHeapPrologue(t *testing.T) {
	const heap = "const heap = new Array(32).fill(undefined);\nheap.push(undefined, null, true, false);\n"
	const allocator = "let heap_next = heap.length;\nfunction dropObject(idx) { heap[idx] = heap_next; heap_next = idx; }\n"
	const vector = "let WASM_VECTOR_LEN = 0;\n"
	const emitted = "let wasm;\r\n\r\n" + heap + allocator + vector
	const module = "let wasm;\nexport function __wbg_set_wasm(val) {\n    wasm = val;\n}\n"
	const bindings = "let imports = {};\nimports['__wbindgen_placeholder__'] = module.exports;\nlet wasm;\nconst { TextEncoder, TextDecoder } = require(`util`);\n"
	for text, want := range map[string]bool{
		module + heap + allocator + vector:                             true,
		bindings + heap + allocator + vector:                           true,
		bindings + heap + vector:                                       false,
		module + "const sample = `" + heap + allocator + vector + "`;": false,
		emitted:                             true,
		"const sample = `" + emitted + "`;": false,
		"let wasm; const fixture = `" + heap + allocator + vector + "`;":                                  false,
		"let wasm;\n" + heap + allocator:                                                                  false,
		"let wasm;\n" + heap + vector:                                                                     false,
		"let wasm;\n" + vector + "export function load(bytes) { return WebAssembly.instantiate(bytes); }": false,
	} {
		if emittedScript(text) != want {
			t.Errorf("%.65q emitted = %v, want %v", text, !want, want)
		}
	}
}

func TestGeneratedDistributionBoundaries(t *testing.T) {
	const license = "/**\n * @licstart info\n * Copyright Example\n * @licend\n */\n"
	const modules = "/******/ var __webpack_modules__ = ({\n/***/ 123:\n/***/ ((module, exports, __webpack_require__) => { return 1 }) });"
	const custom = "/*!\n * FeatureCheck v3.4.5\n * Build https://features.test/download?-window\n * Copyright Example\n * MIT License\n */\n"
	const wrapper = ";(function(scope){var FeatureCheck = {}; scope.FeatureCheck = FeatureCheck;})(window);"
	const runtime = "var Module = {};\nmoduleName = function(){return \"[Emscripten Module object]\"};\nmod.HEAP8 = new Int8Array(bytes);\n"
	const input = "new Buffer(256); fs.readSync(process.stdin.fd,value,0,256,null);\n"
	const end = "WebAssembly.instantiate(bytes, imports);\n"
	for _, sample := range []struct {
		text, id   string
		line       int
		contextual bool
	}{
		{license + modules, "deep-control-flow", 6, true},
		{license + "const example = `" + modules + "`;", "deep-control-flow", 6, false},
		{modules, "deep-control-flow", 1, false},
		{custom + wrapper, "arguments-object", 7, true},
		{custom + wrapper + "\nvar local=1;", "var-declaration", 8, false},
		{custom + ";(function(){var FeatureCheck = 1;})();", "var-declaration", 7, false},
		{runtime + input + end, "deprecated-node-api", 4, true},
		{runtime + input + end + input, "deprecated-node-api", 6, false},
		{runtime + input, "deprecated-node-api", 4, false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/demo.js", Path: "/demo.js"}, sample.text, core.ScriptKindJS)
		finding := rule.NewFinding("demo.js", sample.line, 1, sample.id, "")
		ContextualizeEmittedStyle(source, []*rule.Finding{finding})
		if (finding.String("contextualReason") != "") != sample.contextual {
			t.Errorf("%s %.60q line %d: want contextual=%t", sample.id, sample.text, sample.line, sample.contextual)
		}
	}
	if !documentedUpstreamCopy(parseSource(license+modules)) || documentedUpstreamCopy(parseSource(license+"var local=1;")) {
		t.Error("expected the licensed webpack output alone to mark duplicate ownership")
	}
}
