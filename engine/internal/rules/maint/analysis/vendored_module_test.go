package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestDocumentedBrowserAndVisitorCopies(t *testing.T) {
	files := vfstest.FromMap(map[string]string{}, true)
	check := func(file, id, code, target string, want bool) {
		t.Helper()
		before, _, found := strings.Cut(code, target)
		if !found {
			t.Fatal("target missing from test")
		}
		finding := rule.NewFinding(file, strings.Count(before, "\n")+1, len(before)-strings.LastIndex(before, "\n"), id, "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(files, parseSource(code), "/app", file, findings)
		if (findings[0].String("contextualReason") != "") != want || finding.String("contextualReason") != "" {
			t.Errorf("%s %s: got %q", file, target, findings[0].String("contextualReason"))
		}
	}
	const link = "// https://github.com/ElemeFE/element/blob/master/src/mixins/emitter.js\n"
	const mixin = `function broadcast(componentName, eventName, params) {
  this.$children.forEach(child => {
    var name = child.$options.name
    if (name === componentName) child.$emit.apply(child, [eventName].concat(params))
  })
}
export default { methods: {
  dispatch(componentName, eventName, params) {
    var parent = this.$parent || this.$root
    var name = parent.$options.name
    parent.$emit.apply(parent, [eventName].concat(params))
  },
  broadcast(componentName, eventName, params) { broadcast.call(this, componentName, eventName, params) }
} }`
	for _, target := range []string{"var parent", "var name = child", "var name = parent"} {
		check("mixins/emitter.js", "var-declaration", link+mixin, target, true)
		check("mixins/emitter.js", "var-declaration", mixin, target, false)
	}
	check("mixins/emitter.js", "var-declaration", link+mixin+"\nvar local = load()", "var local", false)
	check("mixins/emitter.js", "var-declaration", link+"var parent = this.$parent || this.$root", "var parent", false)
	check("mixins/emitter.js", "var-declaration", strings.Replace(link+mixin, "var parent", "var local = load()\n    var parent", 1), "var local", false)

	const doc = "/** This is an implementation of\n * https://github.com/swc-project/swc/blob/main/packages/core/src/Visitor.ts\n */\n"
	const visitor = `import type { Program, Module } from '@swc/types'
export class Visitor {
  visitProgram(n: Program) { return this.visitModule(n) }
  visitModule(n: Module) { return n }
}`
	check("ast/Visitor.ts", "large-class", doc+visitor, "Visitor {", true)
	check("ast/Visitor.ts", "large-class", visitor, "Visitor {", false)
	check("ast/Visitor.ts", "large-class", strings.Replace(doc, "implementation of", "example, see", 1)+visitor, "Visitor {", false)
	check("ast/Visitor.ts", "large-class", doc+strings.Replace(visitor, "@swc/types", "./types", 1), "Visitor {", false)
	check("ast/Visitor.ts", "large-class", doc+strings.Replace(visitor, "visitModule(n:", "save(n:", 1), "Visitor {", false)
	check("ast/Visitor.ts", "large-class", doc+visitor+"\nclass Local {}", "Local", false)

	const loader = `(function(m,e,t,r,i,k,a){m[i]=m[i]||function(){(m[i].a=m[i].a||[]).push(arguments)};
m[i].l=1*new Date();k=e.createElement(t),a=e.getElementsByTagName(t)[0],k.async=1,k.src=r,a.parentNode.insertBefore(k,a)})
(window, document, "script", "https://mc.yandex.ru/metrika/tag.js", "ym");`
	const extra = "\nfunction report(a,b,c,d,e,f,g) {}"
	check("static/tracker.js", "long-parameter-list", loader+extra, "function(m", true)
	check("static/tracker.js", "long-parameter-list", loader+extra, "function report", false)
	check("static/tracker.js", "long-parameter-list", strings.Replace(loader, "mc.yandex.ru", "example.org", 1), "function(m", false)
	check("static/tracker.js", "long-parameter-list", strings.Replace(loader, "window,", "custom,", 1), "function(m", false)
	check("static/tracker.js", "long-parameter-list", strings.Replace(loader, "k.src=r", "send(k)", 1), "function(m", false)
}

func TestLegacyModeRequiresMatchingReleaseAndRegistration(t *testing.T) {
	const file = "public/vendor/editor3/mode/text/text.js"
	const manifest = `{"name":"editor","version":"3.2.0","main":"lib/editor.js","repository":{"url":"https://github.com/team/Editor.git"}}`
	const mode = "Editor.defineMode(\"text\", function() {\nreturn {startState: function(){}, token: function(stream){return stream.next();}};\n});\nEditor.defineMIME(\"text/plain\", \"text\");\n"
	for _, sample := range []struct {
		file, manifest, text string
		line                 int
		want                 bool
	}{
		{file, manifest, mode, 2, true},
		{file, manifest, "((" + strings.Replace(mode, "});", "})));", 1), 2, true},
		{file, manifest, strings.Replace(mode, "});", "}),\ncustom = function() { work() };", 1), 4, false},
		{file, manifest, strings.Replace(mode, "});", "}) &&\ncustom();", 1), 4, false},
		{file, manifest, mode + "function custom() {}", 5, false},
		{file, "", mode, 2, false},
		{file, strings.Replace(manifest, "3.2.0", "4.0.0", 1), mode, 2, false},
		{file, strings.Replace(manifest, "Editor.git", "Local.git", 1), mode, 2, false},
		{file, manifest, strings.ReplaceAll(mode, "Editor.", "Local."), 2, false},
		{file, manifest, strings.Replace(mode, `"text"`, `"other"`, 1), 2, false},
		{"public/vendor/editor3/mode/text/local.js", manifest, mode, 2, false},
	} {
		files := vfstest.FromMap(map[string]string{"/app/public/vendor/editor3/package.json": sample.manifest}, true)
		source := parseSource(sample.text)
		finding := rule.NewFinding(sample.file, sample.line, 1, "high-branch-complexity", "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(files, source, "/app", sample.file, findings)
		if (findings[0].String("contextualReason") != "") != sample.want || finding.String("contextualReason") != "" {
			t.Errorf("%+v", sample)
		}
	}
}

func TestReleaseCommaKeepsLocalComplexityAndDuplicates(t *testing.T) {
	const file = "vendor/editor3/mode/text/text.js"
	const banner = "// Editor, copyright (c) by Contributors\n// Distributed under an MIT license: https://editor.org/LICENSE\n"
	const wrapper = `(function(mod){if(define.amd)mod(require("../../lib/editor"));})(function(Editor){Editor.defineMode("text",function(){return {}});})`
	const local = "local = function normalize(value) { const text = value.slice(1).trim().toLowerCase(); if (text.length>10) return text.slice(0,10); return text + value.trim().toUpperCase() + text.trim().slice(0, 1); }"
	files := vfstest.FromMap(map[string]string{}, true)
	for _, text := range []string{wrapper + ",\n" + local + ";", "((" + wrapper + ",\n" + local + "));"} {
		source := parseSource(banner + text)
		findings := []*rule.Finding{rule.NewFinding(file, 4, 1, "deep-control-flow", "")}
		ContextualizeVendoredModule(files, source, "/app", file, findings)
		if findings[0].String("contextualReason") != "" {
			t.Errorf("joined local complexity hidden: %s", text)
		}
		generated := false
		extracted := ExtractImplementations(files, source, file, &generated, nil)
		if extracted == nil || len(extracted.Implementations) == 0 || extracted.UpstreamCopy {
			t.Errorf("joined local duplicate excluded: %s", text)
		}
	}
}

func TestReleaseWrappersNeedMatchingNamesAndNoLocalCode(t *testing.T) {
	const banner = "// Editor, copyright (c) by Contributors\n// Distributed under an MIT license: https://editor.org/LICENSE\n"
	const wrapper = `(function(mod){if(define.amd)mod(require("../../lib/editor"));})(function(Editor){
Editor.defineMode("text",function(){return {}});
});`
	const file = "vendor/editor3/mode/text/text.js"
	const keymap = `(function(mod){if(define.amd)mod(require("../lib/editor"));})(function(Editor){Editor.keyMap.fold = {};});`
	const archived = `/*! 2.5.1 */
var FORMAT;
if (typeof window === 'undefined') window = {};
(function () {
var require;
require=(function(t){return t[1][0].call({})})({1:[function(require,module,exports){}]});
FORMAT = require('format').FORMAT;
if (typeof exports === 'object' && exports) exports.FORMAT = FORMAT;
}());`
	for _, sample := range []struct {
		file, text string
		want       bool
	}{
		{"vendor/format/format.js", archived, true},
		{"vendor/format/local.js", archived, false},
		{"vendor/format/format.js", archived + "\nfunction local() {}", false},
		{"vendor/format/format.js", strings.Replace(archived, "[0].call", "[0].apply", 1), false},
		{"vendor/format/format.js", strings.Replace(archived, "require('format')", "require('local')", 1), false},
		{"src/format/format.js", archived, false},
		{file, banner + wrapper, true},
		{file, wrapper, false},
		{file, banner + wrapper + "\nfunction local() {}", false},
		{file, strings.Replace(banner, "editor.org", "other.org", 1) + wrapper, false},
		{file, banner + strings.Replace(wrapper, "lib/editor", "lib/local", 1), false},
		{file, banner + strings.Replace(wrapper, `"text"`, `"other"`, 1), false},
		{"vendor/editor3/keymap/fold.js", banner + keymap, true},
		{"vendor/editor3/keymap/custom.js", banner + keymap, false},
	} {
		files := vfstest.FromMap(map[string]string{}, true)
		findings := []*rule.Finding{rule.NewFinding(sample.file, 2, 1, "deep-control-flow", ""), rule.NewFinding(sample.file, 2, 1, "unused-local-variable", "")}
		ContextualizeVendoredModule(files, parseSource(sample.text), "/app", sample.file, findings)
		if (findings[0].String("contextualReason") != "") != sample.want || findings[1].String("contextualReason") != "" {
			t.Errorf("%s want contextual %v", sample.file, sample.want)
		}
	}
}

func TestPinnedTypeScriptCopy(t *testing.T) {
	const folder = "/app/src/deps/reader-js/"
	const license = "// Copyright 2020 Contributors\n// Licensed to the Reader Foundation under one or more contributor license agreements.\n"
	const pin = "https://github.com/example/reader-js/tree/0123456789abcdef0123456789abcdef01234567"
	const nestedPin = "https://bitbucket.org/acme/tools\n0123456789abcdef0123456789abcdef01234567\nhttps://bitbucket.org/acme/tools/commits/0123456789abcdef0123456789abcdef01234567"
	const function = "export function check(v: any): v is boolean { return typeof v === 'boolean' }"
	for _, sample := range []struct {
		header, metadata, nested, code, ruleID string
		want                                   bool
	}{
		{license, pin, "", function, "long-parameter-list", true},
		{license, pin, "", function, "large-module", true},
		{license, pin, "", function, "deep-control-flow", true},
		{license, pin, "", function, "double-type-assertion", true},
		{license, pin, "", function, "unreachable-code", false},
		{license, pin + "0", "", function, "large-module", false},
		{license, "https://github.com/example/other/tree/0123456789abcdef0123456789abcdef01234567", "", function, "large-module", false},
		{"", pin, "", function, "large-module", false},
		{"", pin, nestedPin, function, "explicit-any", true},
		{"", pin, nestedPin + "0", function, "explicit-any", false},
		{"", pin, nestedPin, "export function local(v: any) { return v }", "explicit-any", false},
		{"", "", nestedPin, function, "explicit-any", false},
	} {
		file := "src/deps/reader-js/core/acme-tools/src/types.ts"
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/" + file, Path: tspath.Path("/app/" + file)}, sample.header+sample.code, core.ScriptKindTS)
		files := vfstest.FromMap(map[string]string{"/app/src/deps/reader-js.md": sample.metadata, folder + "core/acme-tools/README.md": sample.nested}, true)
		finding := rule.NewFinding(file, 1, 1, sample.ruleID, "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(files, source, "/app", file, findings)
		if (findings[0].String("contextualReason") != "") != sample.want || finding.String("contextualReason") != "" {
			t.Errorf("%+v: got %q", sample, findings[0].String("contextualReason"))
		}
	}
}

func TestDistributedPluginBundle(t *testing.T) {
	const file = "static/jquery.widget-all.js"
	const release = "Copyright (c) Example\n * MIT license\n * @version 2.0.1\n */\n"
	const banner = "/*!\n * jquery.widget.js\n * https://github.com/example/widget/\n * " + release
	const addon = "/*!\n * jquery.widget.tabs.js\n * Extension for jquery.widget.js\n * " + release
	const wrapper = ";(function($, window, document) { work(); }(jQuery, window, document));\n"
	const local = ";(function($) { work(); }(jQuery));\n"
	for _, sample := range []struct {
		header, extension, statement string
		want                         bool
	}{
		{banner, addon, wrapper, true},
		{banner, addon, local, true},
		{banner, addon, "function handler() { work(); }", false},
		{banner, "", wrapper, false},
		{"", addon, wrapper, false},
		{banner, "/*! jquery.widget.tabs.js @version 0.1.0 */\n", wrapper, false},
		{banner, addon + wrapper, local, false},
	} {
		prefix := sample.header + wrapper + sample.extension
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/app/" + file, Path: tspath.Path("/app/" + file)}, prefix+sample.statement, core.ScriptKindJS)
		finding := rule.NewFinding(file, strings.Count(prefix, "\n")+1, 20, "deep-control-flow", "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(nil, source, "/app", file, findings)
		if (findings[0].String("contextualReason") != "") != sample.want || finding.String("contextualReason") != "" {
			t.Errorf("%+v: got %q", sample, findings[0].String("contextualReason"))
		}
	}
}

func TestGeneratedTemplateRequiresMatchingMetadata(t *testing.T) {
	const client = "client/requests/core/request.ts"
	const services = "/app/client/requests/services.gen.ts"
	const notice = "// This file is auto-generated by @hey-api/openapi-ts\n"
	const reference = "import { request as __request } from './core/request';"
	const helper = "import type { OpenAPIConfig } from './OpenAPI';\nimport { CancelablePromise } from './CancelablePromise';\nexport const base64 = (str: string): string => { try { return btoa(str); } catch (err) {\n// @ts-ignore\nreturn Buffer.from(str).toString('base64'); }};\n"
	const request = helper + "export const request = <T>(config: OpenAPIConfig, options: ApiRequestOptions<T>): CancelablePromise<T> => { return new CancelablePromise(async (resolve, reject, onCancel) => {}); };"
	const icon = "src/icons/MapPin.tsx"
	const index = "/app/src/icons/index.ts"
	const generated = "// This file is auto-generated by scripts/generate-icons.mjs — do not edit manually.\n"
	const exported = "export { MapPin } from './MapPin';"
	const component = "import * as React from 'react';\nimport type { SVGProps, FC } from 'react';\ninterface Props extends SVGProps<SVGSVGElement> {size?: number;}\nexport const MapPin: FC<Props> = ({size=20,...props}) => (<svg width={size} {...props}><path d='M0 0'/></svg>);\nMapPin.displayName = 'MapPin';"
	for _, sample := range []struct {
		file, text, metadata, contents string
		line                           int
		want                           bool
	}{
		{client, request, services, notice + reference, 4, true},
		{client, request, services, reference, 4, false},
		{client, request, services, notice + "import {request} from './local';", 4, false},
		{client, helper, services, notice + reference, 4, false},
		{client, request + "\n// @ts-ignore\nlocal();", services, notice + reference, 7, false},
		{"../" + client, request, services, notice + reference, 4, false},
		{icon, component, index, generated + exported, 1, true},
		{icon, component, index, exported, 1, false},
		{icon, component, index, generated + "export { MapPin } from './Other';", 1, false},
		{icon, component + "\nexport const local=1;", index, generated + exported, 1, false},
		{icon, component, index, generated + exported, 2, false},
		{icon, "import * as React from 'react';\nexport const MapPin=()=> <svg/>;", index, generated + exported, 1, false},
	} {
		kind, id, name := core.ScriptKindTS, "ts-suppression-without-reason", "/app/"+client
		if sample.metadata == index {
			kind, id, name = core.ScriptKindTSX, "unused-import", "/app/"+icon
		}
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}, sample.text, kind)
		fs := vfstest.FromMap(map[string]string{sample.metadata: sample.contents}, true)
		saved := rule.NewFinding(sample.file, sample.line, 1, id, "")
		findings := []*rule.Finding{saved}
		ContextualizeVendoredModule(fs, source, "/app", sample.file, findings)
		if (findings[0].String("contextualReason") != "") != sample.want || saved.String("contextualReason") != "" {
			t.Errorf("%s line %d %.64q: want contextual=%v", sample.file, sample.line, sample.contents, sample.want)
		}
	}
}

func TestVendoredModuleNeedsMatchingOrigin(t *testing.T) {
	const folder = "/app/libs/textTools/"
	const license = "Copyright Fixture Authors. All rights reserved."
	const upstream = "Parts derived from https://github.com/example/utility repository:\n\n" + license
	const origin = "/* lint */\n'use strict';\n// Source: https://github.com/example/node-text-tools\n"
	const issue = "https://github.com/example/node-text-tools/issues/4"
	const export = "module.exports = function parse(a,b,c,d,e,f){return a};"
	const link = "// https://github.com/example/word-counter/blob/main/index.js\n"
	for _, sample := range []struct {
		name, header, entry, license string
		want                         bool
	}{
		{"main.js", "", origin, license, true},
		{"sub/util.js", "// See " + issue + "\n", "", license, true},
		{"sub/util.js", "/* See " + issue + " */\n", "", license, true},
		{"sub/util.js", "const link = '" + issue + "';\n", "", license, false},
		{"sub/util.js", "process.emitWarning('See " + issue + "');\n", "", license, false},
		{"sub/util.js", "const local = 1;\n// See " + issue + "\n", "", license, false},
		{"nested/helpers/util.js", "// Copyright Fixture Authors.\n", "", upstream, true},
		{"parse.js", "// Copyright Acme Inc.\n", "", "Copyright Acme Inc. All rights reserved.", false},
		{"main.js", "// Copyright Fixture Authors.\n", "", "Project homepage https://github.com/example/tool\n" + license, false},
		{"main.js", "// Copyright Fixture Authors.\n", "", license + "\nParts copied from https://github.com/example/utility\nCopyright Others.", false},
		{"one/two/three/util.js", "", origin, license, false},
		{"main.js", "", origin, "", false},
		{"main.js", "", "", license, false},
		{"main.js", "// Copyright Other Authors.\n", "", license, false},
		{"main.js", "", "// Source: https://github.com/example/other\n", license, false},
		{"main.js", "", "const demo = `" + origin + "`;", license, false},
		{"sub/util.js", "require('text-tools');", "", license, false},
		{"wordCounter.js", link, "", "", true},
		{"caller.js", link, "", "", false},
		{"wordCounter.js", link + "const custom = 1;\n", "", "", false},
	} {
		file := folder + sample.name
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: file, Path: tspath.Path(file)}, sample.header+export, core.ScriptKindJS)
		files := vfstest.FromMap(map[string]string{folder + "index.js": sample.entry, folder + "LICENSE": sample.license}, true)
		style := rule.NewFinding(file, 1, 1, "long-parameter-list", "")
		other := rule.NewFinding(file, 1, 1, "unreachable-code", "")
		findings := []*rule.Finding{style, other}
		ContextualizeVendoredModule(files, source, "/app", "libs/textTools/"+sample.name, findings)
		if (findings[0].String("contextualReason") != "") != sample.want || findings[1] != other || style.String("contextualReason") != "" {
			t.Errorf("%+v: got %q", sample, findings[0].String("contextualReason"))
		}
	}
}

func TestThirdPartyReadmeRequiresExplicitSourceAndFileList(t *testing.T) {
	const origin = "These files are from the [Engine](https://github.com/example/engine) repository:\r\n"
	const files = "- other.js\r\n- decoder.worker.js\r\n"
	for _, sample := range []struct {
		folder, readme string
		want           bool
	}{
		{"3rdparty", origin + files, true},
		{"third-party", origin + files, true},
		{"third_party", origin + files, true},
		{"3rd-party", origin + files, true},
		{"3rd_party", origin + files, true},
		{"thirdparty", origin + files, true},
		{"vendor", origin + files, true},
		{"src", origin + files, false},
		{"3rdparty", "These files are from our project:\n" + files, false},
		{"3rdparty", "See https://github.com/example/engine\n" + files, false},
		{"3rdparty", origin + "- other.js\n\nLocal adapters:\n" + files, false},
		{"3rdparty", origin + "- decoder.worker.jsx\n", false},
		{"3rdparty", origin + "- nested/decoder.worker.js\n", false},
	} {
		file := sample.folder + "/decoder.worker.js"
		fs := vfstest.FromMap(map[string]string{"/app/" + sample.folder + "/README.md": sample.readme}, true)
		for _, id := range []string{"unused-local-function", "unused-local-variable", "var-declaration", "unreachable-code"} {
			saved := rule.NewFinding(file, 1, 1, id, "")
			findings := []*rule.Finding{saved}
			ContextualizeVendoredModule(fs, parseSource("var local;"), "/app", file, findings)
			if (findings[0].String("contextualReason") != "") != (sample.want && id != "unreachable-code") || saved.String("contextualReason") != "" {
				t.Errorf("%s %s %q: unexpected contextualization", file, id, sample.readme)
			}
		}
	}
}

type redirectedMetadata struct{ vfs.FS }

func (redirectedMetadata) Realpath(name string) string    { return "/other" + name }
func (redirectedMetadata) ReadFile(string) (string, bool) { panic("read outside module") }

func TestVendoredModuleKeepsProjectBoundary(t *testing.T) {
	const file = "libs/widget/parse.js"
	source := parseSource("module.exports = parse;")
	fs := vfstest.FromMap(map[string]string{"/app/libs/widget/LICENSE": "Copyright Example", "/app/libs/widget/index.js": "// Source: https://github.com/example/widget"}, true)
	if copiedModule(redirectedMetadata{fs}, source, "/app", file) {
		t.Error("followed redirected metadata")
	}
	for _, outside := range []string{"../libs/widget/page.js", "/app/libs/widget/main.js", "C:/libs/widget/page.js", "libs/widget/../parse.js"} {
		if copiedModule(nil, source, "/app", outside) {
			t.Errorf("accepted %s", outside)
		}
	}
}

func TestOpenAPIFilesListIsExactAndNotCachedWithSource(t *testing.T) {
	const file = "pkg/models/A.ts"
	const listing = "/app/pkg/.openapi-generator/FILES"
	const text = "import {Thing} from './lib'; export class Generated {}"
	for _, test := range []struct {
		record string
		want   bool
	}{
		{"README.md\r\nmodels/A.ts\r\n", true},
		{"models/A.ts", true},
		{"models/A.tsx\n", false},
		{"manual/models/A.ts\n", false},
		{"../models/A.ts\n", false},
		{"", false},
	} {
		files := vfstest.FromMap(map[string]string{listing: test.record, "/app/.openapi-generator/FILES": "pkg2/models/A.ts"}, true)
		unused := rule.NewFinding(file, 1, 1, "unused-import", "")
		size := rule.NewFinding(file, 1, 1, "large-class", "")
		dead := rule.NewFinding(file, 1, 1, "unreachable-code", "")
		findings := []*rule.Finding{unused, size, dead}
		ContextualizeVendoredModule(files, parseSource(text), "/app", file, findings)
		if (findings[0].String("contextualReason") != "") != test.want || (findings[1].String("contextualReason") != "") != test.want ||
			(dead.String("contextualReason") != "" || unused.String("contextualReason") != "") {
			t.Errorf("record %q: want only generated imports and size contextual=%t", test.record, test.want)
		}
	}
}
