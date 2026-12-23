package analysis

import (
	"path"
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func mostlyCompiledDart(source *ast.SourceFile, header string) bool {
	statements := source.Statements.Nodes
	if !strings.Contains(header, "dartNodePreambleSelf") || len(statements) == 0 {
		return false
	}
	last := statements[len(statements)-1]
	return sharedmisc.IsDartProgram(source, last) && last.End()-tsx.Start(source, last) > len(source.Text())/2
}

var pluginRelease = regexp.MustCompile(`\bVersion:\s+(\d+\.\d+\.\d+)\b`)

func versionedJQueryPlugin(source *ast.SourceFile, banner, name string) bool {
	version := pluginRelease.FindStringSubmatch(banner)
	if version == nil || !strings.Contains(strings.ToLower(banner), name+" plugin for jquery") ||
		!strings.Contains(banner, "jquery-"+name+".") {
		return false
	}
	if !directFactoryCall(source) {
		return false
	}
	text := source.Text()
	header := text[:min(len(text), 2*generatedHeaderLength)]
	return strings.Contains(header, "$."+name+" = $."+name+" || {") && strings.Contains(header, `version: "`+version[1]+`"`) &&
		strings.Contains(text, "$.fn."+name+" = $.fn."+name+" || function") && strings.HasSuffix(strings.TrimSpace(text), "})(jQuery, window);")
}

var controlsRelease = regexp.MustCompile(`^// script\.aculo\.us controls\.js v\d+\.\d+\.\d+,`)

func contextualizePrototypeControls(source *ast.SourceFile, header string, findings []*rule.Finding) {
	if path.Base(source.FileName()) != "controls.js" || !controlsRelease.MatchString(header) || !strings.Contains(header, "// Copyright") ||
		!strings.Contains(header, "// script.aculo.us is freely distributable under the terms of an MIT-style license.") {
		return
	}
	for _, finding := range findings {
		if finding.RuleID() != "deep-control-flow" || finding.String("contextualReason") != "" {
			continue
		}
		statement, _ := containingStatement(source, finding)
		if statement == nil || !ast.IsExpressionStatement(statement) || !ast.IsAssignmentExpression(statement.Expression(), true) {
			continue
		}
		body := source.Text()[tsx.Start(source, statement):statement.End()]
		if strings.HasPrefix(body, "Autocompleter.Local = Class.create(Autocompleter.Base, {") &&
			strings.Contains(body, "this.options = Object.extend({") && strings.Contains(body, "partialSearch: true") {
			finding.Set("contextualReason", "This control belongs to a script.aculo.us distribution. Check upstream changes before editing it.")
		}
	}
}

// A chained call or comma expression can add local behavior to a release
// without introducing a second top-level statement.
func directFactoryCall(source *ast.SourceFile) bool {
	if !singleScriptExpression(source) {
		return false
	}
	statements := source.Statements.Nodes
	expression := ast.SkipParentheses(statements[len(statements)-1].Expression())
	return ast.IsCallExpression(expression) && ast.IsFunctionExpression(ast.SkipParentheses(expression.Expression()))
}

var markRelease = regexp.MustCompile(`\* mark\.js v\d+\.\d+\.\d+\b`)
var jqueryReleaseFile = regexp.MustCompile(`^jquery(-ui)?-(\d+\.\d+\.\d+)\.js$`)

var rollupRenamedExport = regexp.MustCompile(`\b([\w$]+)\$\d+ as ([\w$]+)\b`)
var rollupNamespaceCall = regexp.MustCompile(`^var [\w$]+ = (?:/\*#__PURE__\*/)?_mergeNamespaces\(\{\s*__proto__: null,`)

// Rollup can emit both a full and a stripped distribution. Require its namespace
// helper, a corresponding call and a deduplicated binding in the final export.
func rollupNamespaceBundle(source *ast.SourceFile, header string) bool {
	if !strings.HasPrefix(header, "function _mergeNamespaces(n, m) {") ||
		!javaScriptName.Test(source.FileName()) || len(source.Text()) <= largeBundleCharacters {
		return false
	}
	statements := source.Statements.Nodes
	if len(statements) < 3 || len(source.Diagnostics()) != 0 || !ast.IsFunctionDeclaration(statements[0]) || !ast.IsExportDeclaration(statements[len(statements)-1]) {
		return false
	}
	helper := tsx.Text(source, statements[0])
	if !strings.Contains(helper, "Object.getOwnPropertyDescriptor(e, k)") || !strings.Contains(helper, "return Object.freeze(n);") {
		return false
	}
	exports := tsx.Text(source, statements[len(statements)-1])
	renamed := rollupRenamedExport.FindStringSubmatch(exports)
	if renamed == nil || renamed[1] != renamed[2] || strings.Contains(exports, "/") {
		return false
	}
	for _, statement := range statements {
		if ast.IsVariableStatement(statement) && rollupNamespaceCall.MatchString(tsx.Text(source, statement)) {
			return true
		}
	}
	return false
}

// A release banner alone cannot distinguish a redistribution from a local
// extension. Require a matching entry name and an intact factory call.
func upstreamScript(source *ast.SourceFile, header string) bool {
	if rollupNamespaceBundle(source, header) {
		return true
	}
	if !strings.HasPrefix(header, "/*") || !strings.HasSuffix(source.FileName(), ".js") {
		return false
	}
	if distributedCompilerScript(source, header) {
		return true
	}
	name := path.Base(source.FileName())
	if name == "mockServiceWorker.js" {
		return distributedMockWorker(source, header)
	}
	if !strings.HasPrefix(header, "/*!") || !directFactoryCall(source) {
		return false
	}
	banner, wrapper, closed := strings.Cut(header, "*/")
	if !closed || !strings.Contains(banner, "Copyright") {
		return false
	}
	text := source.Text()
	tail := strings.TrimSpace(text[max(0, len(text)-generatedHeaderLength):])
	if name == "mark.js" {
		beforeEnd, closed := strings.CutSuffix(tail, "})));")
		return closed && markRelease.MatchString(banner) && strings.Contains(banner, "https://markjs.io/") &&
			strings.Contains(banner, "MIT license") && strings.Contains(wrapper, "module.exports = factory(") &&
			strings.Contains(wrapper, "define.amd") && strings.Contains(wrapper, "global.Mark = factory()") &&
			strings.HasSuffix(strings.TrimSpace(beforeEnd), "return Mark;")
	}
	release := jqueryReleaseFile.FindStringSubmatch(name)
	if release == nil {
		return false
	}
	version := release[2]
	if release[1] == "-ui" {
		return strings.HasPrefix(banner, "/*! jQuery UI - v"+version+" - ") && strings.Contains(banner, "jqueryui.com") &&
			strings.Contains(banner, "Licensed MIT") && strings.Contains(wrapper, "factory( jQuery );") &&
			strings.Contains(wrapper, "define.amd") && strings.Contains(wrapper, `$.ui.version = "`+version+`";`)
	}
	beforeEnd, closed := strings.CutSuffix(tail, "} );")
	return closed && strings.Contains(strings.ReplaceAll(banner, "\r\n", "\n"), "jQuery JavaScript Library v"+version+"\n") &&
		strings.Contains(banner, "https://jquery.com/") && strings.Contains(banner, "MIT license") &&
		strings.Contains(wrapper, "module.exports = global.document") && strings.Contains(tail, "define.amd") &&
		strings.Contains(tail, "window.jQuery = window.$ = jQuery;") && strings.HasSuffix(strings.TrimSpace(beforeEnd), "return jQuery;")
}

// These distributions contain generated namespaces or a sequence of compiled
// modules. Reject additional top-level application code even with a valid banner.
func distributedCompilerScript(source *ast.SourceFile, header string) bool {
	if !strings.HasPrefix(header, "/*") || !strings.HasSuffix(source.FileName(), ".js") {
		return false
	}
	switch path.Base(source.FileName()) {
	case "typescriptServices.js", "typescriptServices-amd.js":
		return strings.Contains(header, "Copyright (c) Microsoft Corporation.") &&
			strings.Contains(header, "Licensed under the Apache License, Version 2.0") &&
			strings.Contains(header, "var __generator = (this && this.__generator)") && typescriptServices(source)
	case "main.js":
		return strings.Contains(header, "Copyright (C) Microsoft Corporation.") &&
			strings.Contains(header, "function $load(name, factory)") && strings.Contains(header, "//# sourceMappingURL=_prefix.js.map") &&
			mappedModuleBundle(source)
	}
	return false
}

var servicesExport = regexp.MustCompile(`^export const (\w+) = ts\.(\w+);$`)
var servicesHelper = regexp.MustCompile(`^var __\w+ = \(this && this\.__\w+\) \|\| \(?function`)
var servicesAMD = regexp.MustCompile(`^define\("[\w/-]+/typescriptServices", \[\], function\(\) \{ return ts; \}\);$`)

func typescriptServices(source *ast.SourceFile) bool {
	text := source.Text()
	tail := text[max(0, len(text)-generatedHeaderLength):]
	if !strings.Contains(tail, "//# sourceMappingURL=typescriptServices.out.js.map") {
		return false
	}
	namespaces, exports := 0, 0
	for _, node := range source.Statements.Nodes {
		statement := text[tsx.Start(source, node):node.End()]
		switch {
		case statement == `"use strict";`, statement == "var ts;", statement == "var TypeScript;",
			statement == "var toolsVersion = ts.versionMajorMinor;", statement == "var debugObjectHost = (function () { return this; })();":
		case ast.IsVariableStatement(node) && len(node.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes) == 1 &&
			servicesHelper.MatchString(statement):
		case strings.HasPrefix(statement, "(function (ts) {") && strings.HasSuffix(statement, "})(ts || (ts = {}));"):
			namespaces++
		case strings.HasPrefix(statement, "(function (TypeScript) {") && strings.HasSuffix(statement, "})(TypeScript || (TypeScript = {}));"):
		case servicesAMD.MatchString(statement):
			exports++
		default:
			match := servicesExport.FindStringSubmatch(statement)
			if match == nil || match[1] != match[2] {
				return false
			}
			exports++
		}
	}
	return namespaces >= 2 && exports > 0
}

func mappedModuleBundle(source *ast.SourceFile) bool {
	text := source.Text()
	nodes := source.Statements.Nodes
	if len(nodes) < 6 || !strings.HasSuffix(strings.TrimSpace(text), "//# sourceMappingURL=_suffix.js.map") {
		return false
	}
	statement := func(node *ast.Node) string { return text[tsx.Start(source, node):node.End()] }
	if statement(nodes[0]) != "'use strict';" || statement(nodes[1]) != "var $map = {};" ||
		!strings.HasPrefix(statement(nodes[2]), "function $load(name, factory)") ||
		statement(nodes[len(nodes)-1]) != "module.exports = $map['./main'].exports;" {
		return false
	}
	for _, node := range nodes[3 : len(nodes)-1] {
		call, ok := strings.CutPrefix(statement(node), "$load('./")
		name, body, wrapped := strings.Cut(call, "', function(require, module, exports) {")
		module, closed := strings.CutSuffix(body, "});")
		if !ok || !wrapped || !closed || !strings.HasSuffix(strings.TrimSpace(module), "//# sourceMappingURL="+name+".js.map") {
			return false
		}
	}
	return strings.HasPrefix(statement(nodes[len(nodes)-2]), "$load('./main',")
}

// MSW copies a standalone worker into each public directory. Requiring the
// complete top-level sequence keeps custom service workers in the comparison.
func distributedMockWorker(source *ast.SourceFile, header string) bool {
	if !strings.Contains(header, "* Mock Service Worker.") || !strings.Contains(header, "* @see https://github.com/mswjs/msw") ||
		!strings.Contains(header, "* - Please do NOT modify this file.") {
		return false
	}
	prefixes := [...]string{
		"const PACKAGE_VERSION =", "const INTEGRITY_CHECKSUM =", "const IS_MOCKED_RESPONSE =", "const activeClientIds =",
		"self.addEventListener('install',", "self.addEventListener('activate',", "self.addEventListener('message',", "self.addEventListener('fetch',",
		"async function handleRequest(", "async function resolveMainClient(", "async function getResponse(",
		"function sendToClient(", "async function respondWithMock(",
	}
	if len(source.Statements.Nodes) != len(prefixes) {
		return false
	}
	for index, statement := range source.Statements.Nodes {
		if !strings.HasPrefix(source.Text()[tsx.Start(source, statement):statement.End()], prefixes[index]) {
			return false
		}
	}
	return true
}
