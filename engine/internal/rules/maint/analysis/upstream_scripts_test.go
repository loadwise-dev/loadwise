package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestDistributedCompilerScripts(t *testing.T) {
	const compiler = `/*! Copyright (c) Microsoft Corporation. All rights reserved.
Licensed under the Apache License, Version 2.0 */
"use strict";
var __assign = (this && this.__assign) || function () {};
var __generator = (this && this.__generator) || function () {};
var ts;
(function (ts) { ts.versionMajorMinor = "3.4"; })(ts || (ts = {}));
var ts;
(function (ts) { ts.createLanguageService = createLanguageService; })(ts || (ts = {}));
var toolsVersion = ts.versionMajorMinor;
//# sourceMappingURL=typescriptServices.out.js.map
`
	const amd = compiler + `define("editor/lib/typescriptServices", [], function() { return ts; });`
	const esm = compiler + `export const createLanguageService = ts.createLanguageService;`
	const modules = `/* Copyright (C) Microsoft Corporation. All rights reserved. */
'use strict';
var $map = {};
function $load(name, factory) { var mod = {}; factory.call(this, requireFunc, mod, mod.exports); $map[name] = mod; }
//# sourceMappingURL=_prefix.js.map
$load('./parse', function(require, module, exports) {
exports.parse = parse;
//# sourceMappingURL=parse.js.map
});
$load('./main', function(require, module, exports) {
exports.parse = require('./parse').parse;
//# sourceMappingURL=main.js.map
});
module.exports = $map['./main'].exports;
//# sourceMappingURL=_suffix.js.map`
	for name, script := range map[string]string{
		"typescriptServices.js": esm, "typescriptServices-amd.js": amd, "main.js": modules,
	} {
		check := func(text string, want bool) {
			t.Helper()
			source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + name, Path: tspath.Path("/" + name)}, text, core.ScriptKindJS)
			style := rule.NewFinding(name, 5, 1, "deep-control-flow", "")
			other := rule.NewFinding(name, 5, 1, "unused-export", "")
			ContextualizeEmittedStyle(source, []*rule.Finding{style, other})
			if documentedUpstreamCopy(source) != want || (style.String("contextualReason") != "") != want || other.String("contextualReason") != "" {
				t.Errorf("want distributed=%t for %s: %.80q", want, name, text)
			}
		}
		check(script, true)
		check(script+"\nrunLocal();", false)
		check(strings.Replace(script, "Copyright", "Example", 1), false)
		check(strings.Replace(script, "sourceMappingURL=", "source=", 1), false)
		check(strings.Replace(script, ";", "; runLocal();", 1), false)
		if script == modules {
			check(strings.Replace(script, "parse.js.map", "other.js.map", 1), false)
		} else {
			check(strings.Replace(script, "var ts;", "var ts; function local() {}", 1), false)
		}
	}
}

func TestDistributedScriptDuplicates(t *testing.T) {
	const worker = `/* eslint-disable */
/* tslint:disable */
/**
 * Mock Service Worker.
 * @see https://github.com/mswjs/msw
 * - Please do NOT modify this file.
 */
const PACKAGE_VERSION = '2.1.2'
const INTEGRITY_CHECKSUM = 'fixture'
const IS_MOCKED_RESPONSE = Symbol('isMockedResponse')
const activeClientIds = new Set()
self.addEventListener('install', function () {})
self.addEventListener('activate', function () {})
self.addEventListener('message', function () {})
self.addEventListener('fetch', function () {})
async function handleRequest() {}
async function resolveMainClient() {}
async function getResponse() {}
function sendToClient() {}
async function respondWithMock() { return mockedResponse }`
	const jquery = `/*! jQuery JavaScript Library v3.5.0
 * https://jquery.com/
 * Copyright JS Foundation
 * Released under the MIT license */
( function( global, factory ) {
	module.exports = global.document ? factory(global) : null;
}(this, function() {
	if (define.amd) define("jquery");
	window.jQuery = window.$ = jQuery;
	return jQuery;
} );`
	const ui = `/*! jQuery UI - v1.12.3 - 2020-01-01
* http://jqueryui.com
* Includes: widget.js
* Copyright jQuery Foundation and other contributors; Licensed MIT */
(function( factory ) {
	if (define.amd) define([ "jquery" ], factory ); else factory( jQuery );
}(function( $ ) {
	var version = $.ui.version = "1.12.3";
}));`
	const mark = `/*!****
* mark.js v8.1.2
* https://markjs.io/
* Copyright (c) 2018
* Released under the MIT license */
(function (global, factory) {
	typeof exports === 'object' ? module.exports = factory() :
	define.amd ? define(factory) : (global.Mark = factory());
}(this, (function () { return Mark; })));`
	for name, script := range map[string]string{
		"mockServiceWorker.js": worker, "jquery-3.5.0.js": jquery, "jquery-ui-1.12.3.js": ui, "mark.js": mark,
	} {
		t.Run(name, func(t *testing.T) {
			verify := func(file, text string, want bool) {
				t.Helper()
				source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + file, Path: tspath.Path("/" + file)}, text, core.ScriptKindJS)
				if documentedUpstreamCopy(source) != want {
					t.Errorf("expected upstream=%t for %s %.60q", want, file, text)
				}
			}
			verify(name, script, true)
			verify(name, script+"\nfunction local() {}", false)
			verify("custom.js", script, false)
			verify(name, strings.ReplaceAll(strings.ReplaceAll(script, "Copyright", "Example"), "Please do NOT modify", "Please modify"), false)
			if name != "mockServiceWorker.js" {
				verify(name, strings.TrimSuffix(script, ";")+", local();", false)
				verify(name, strings.TrimSuffix(script, ";")+".extend(local());", false)
				if strings.HasPrefix(name, "jquery-") {
					verify(name, strings.Replace(script, " v", " v9", 1), false)
				}
			}
		})
	}
}

func TestLicensedPluginControlFlow(t *testing.T) {
	const watermark = `/* Watermark plugin for jQuery
Version: 3.1.3
http://jquery-watermark.googlecode.com/
Copyright (c) 2010
Dual licensed under the MIT or GPL Version 2 licenses. */
(function ($, window, undefined) {
$.watermark = $.watermark || { version: "3.1.3" };
$.fn.watermark = $.fn.watermark || function () {};
})(jQuery, window);`
	const controls = `// script.aculo.us controls.js v1.8.3, 2009
// Copyright (c) 2009
// script.aculo.us is freely distributable under the terms of an MIT-style license.
// For details, see the script.aculo.us web site: http://script.aculo.us/
Autocompleter.Local = Class.create(Autocompleter.Base, {
	setOptions: function(options) { this.options = Object.extend({ partialSearch: true }, options); }
});
function custom() {}`
	for _, sample := range []struct {
		file, text string
		line       int
		want       bool
	}{
		{"controls.js", controls, 6, true},
		{"controls.js", controls, 8, false},
		{"controls.js", strings.Replace(controls, "Autocompleter.Local", "MyWidget", 1), 6, false},
		{"jquery.watermark.js", watermark, 7, true},
		{"jquery.watermark.js", strings.Replace(watermark, "3.1.3", "1.0.1", 1), 7, false},
		{"jquery.watermark.js", watermark + "\nfunction custom() {}", 10, false},
	} {
		source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + sample.file, Path: tspath.Path("/" + sample.file)}, sample.text, core.ScriptKindJS)
		finding := rule.NewFinding(sample.file, sample.line, 1, "deep-control-flow", "")
		ContextualizeEmittedStyle(source, []*rule.Finding{finding})
		if (finding.String("contextualReason") != "") != sample.want {
			t.Errorf("%s line %d: want contextual=%t", sample.file, sample.line, sample.want)
		}
	}
}
