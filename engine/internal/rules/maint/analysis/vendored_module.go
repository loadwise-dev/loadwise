package analysis

import (
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	libraryFolder     = regexp.MustCompile(`(?:^|/)(?:libs|vendor|third[-_]party)/`)
	moduleOrigin      = regexp.MustCompile(`(?m)^//\s*Source:\s+https://github\.com/[\w.-]+/([\w.-]+)/?\s*$`)
	moduleIssue       = regexp.MustCompile(`https://github\.com/[\w.-]+/([\w.-]+)/issues/\d+`)
	upstreamCopyright = regexp.MustCompile(`(?i)\b(?:originating|derived|copied|taken) from\s+(?:the\s+)?https?://[\w.-]+/[\w./-]+(?:\s+repository)?[:.]?[\s"']+Copyright ([^\r\n]+)`)
	moduleLink        = regexp.MustCompile(`^//\s*https://github\.com/[\w.-]+/([\w.-]+)/blob/[^/\s]+/index\.js\s+module\.exports\s*=`)
)

var (
	treePin      = regexp.MustCompile(`^https://github\.com/([\w.-]+)/([\w.-]+)/tree/[a-f0-9]{40}/?$`)
	nestedOrigin = regexp.MustCompile(`^https://bitbucket\.org/([\w.-]+)/([\w.-]+)$`)
	revision     = regexp.MustCompile(`^[a-f0-9]{40}$`)
	pinMetadata  = rule.NewKey[*sync.Map]("maint.pinned-library")
)

// Multiple files in a copy share its pin. Retain the bounded metadata only
// for a scan whose filesystem allows answers to be shared.
func pinnedMetadata(files vfs.FS, name string) string {
	carrier, ok := files.(interface{ LoadwiseScan() *rule.Scan })
	if !ok || carrier.LoadwiseScan() == nil || !carrier.LoadwiseScan().SharesDiskAnswers {
		return moduleMetadata(files, name)
	}
	cache := pinMetadata.InScan(carrier.LoadwiseScan(), func() *sync.Map { return &sync.Map{} })
	read, _ := cache.LoadOrStore(name, sync.OnceValue(func() string { return moduleMetadata(files, name) }))
	return read.(func() string)()
}

// An unlicensed subdirectory requires its own independent pin as well as
// the outer library's. Only accept an exact URL, revision and commit link.
func nestedCopy(files vfs.FS, folder string) bool {
	parts := strings.Split(strings.ReplaceAll(strings.TrimSpace(pinnedMetadata(files, folder+"/README.md")), "\r\n", "\n"), "\n")
	if len(parts) != 3 || !revision.MatchString(parts[1]) || parts[2] != parts[0]+"/commits/"+parts[1] {
		return false
	}
	match := nestedOrigin.FindStringSubmatch(parts[0])
	if match == nil {
		return false
	}
	packageName, found := strings.CutPrefix(path.Base(folder), match[1]+"-")
	return found && packageName != "" && strings.HasSuffix(match[2], packageName)
}

func pinnedLibrary(files vfs.FS, root, file string, licensed bool) bool {
	if files == nil || root == "" || !fs.ValidPath(file) || strings.ContainsAny(file, ":\\") {
		return false
	}
	const maxDepth = 5
	relative := path.Dir(file)
	for depth := 0; relative != "." && depth < maxDepth; depth++ {
		folder := path.Join(strings.ReplaceAll(root, "\\", "/"), relative)
		if files.FileExists(folder + "/package.json") {
			return false
		}
		if licensed {
			link := treePin.FindStringSubmatch(strings.TrimSpace(pinnedMetadata(files, folder+".md")))
			if link != nil && link[2] == path.Base(folder) {
				return true
			}
		} else if strings.Contains(path.Base(folder), "-") && nestedCopy(files, folder) {
			licensed = true
		}
		relative = path.Dir(relative)
	}
	return false
}

// PinnedForkExport checks the owner named by the source license against a
// fork declaration beside the library, after project-wide export analysis.
func PinnedForkExport(files vfs.FS, root, file string) bool {
	if files == nil || root == "" || !strings.HasSuffix(file, ".ts") || !strings.Contains(file, "party/") ||
		!fs.ValidPath(file) || strings.ContainsAny(file, ":\\") {
		return false
	}
	relative := path.Dir(file)
	for relative != "." && !thirdPartyDirectory.MatchString(path.Base(path.Dir(relative))) {
		relative = path.Dir(relative)
	}
	if relative == "." {
		return false
	}
	root = strings.ReplaceAll(root, "\\", "/")
	folder := path.Join(root, relative)
	if files.FileExists(folder + "/package.json") {
		return false
	}
	note := strings.TrimSpace(pinnedMetadata(files, folder+".md"))
	prefix, rest, _ := strings.Cut(note, "\n")
	link, _, _ := strings.Cut(rest, "\n")
	pin := treePin.FindStringSubmatch(strings.TrimSpace(link))
	if strings.TrimSpace(prefix) != "Forked from:" || pin == nil {
		return false
	}
	name := strings.TrimPrefix(pin[2], "incubator-")
	if path.Base(folder) != pin[1]+"-"+name {
		return false
	}
	header := leadingComments(pinnedMetadata(files, path.Join(root, file)))
	return strings.Contains(header, "@license") && strings.Contains(strings.ToLower(header), "licensed to the "+strings.ToLower(pin[1])+" ")
}

func sameModule(directory, repository string) bool {
	name := strings.ReplaceAll(strings.TrimPrefix(repository, "node-"), "-", "")
	return strings.EqualFold(strings.ReplaceAll(directory, "-", ""), name)
}

func leadingComments(entry string) string {
	end := 0
	for comment := range scanner.GetLeadingCommentRanges(nil, entry, 0) {
		end = comment.End()
	}
	return entry[:end]
}

func sourceAttribution(entry string) string {
	header := leadingComments(entry)
	body := strings.TrimSpace(entry[len(header):])
	if strings.HasPrefix(body, `"use strict";`) || strings.HasPrefix(body, "'use strict';") {
		header += leadingComments(body[len(`"use strict";`):])
	}
	if origin := moduleOrigin.FindStringSubmatch(header); origin != nil {
		return origin[1]
	}
	return ""
}

func moduleMetadata(files vfs.FS, name string) string {
	return sharedmisc.ReadDistributionMetadata(files, name)
}

// An independently licensed directory can still be a project workspace.
// Require an explicit origin, a reference back to the library's issue
// tracker, or a copyright attributed to a specific upstream in the licence.
func licensedModule(files vfs.FS, folder, header string) bool {
	license := moduleMetadata(files, folder+"/LICENSE")
	if !strings.Contains(license, "Copyright") {
		return false
	}
	firstLine, _, _ := strings.Cut(header, "\n")
	if notice, ok := strings.CutPrefix(firstLine, "// Copyright "); ok && strings.HasSuffix(strings.TrimSpace(notice), ".") {
		for _, attribution := range upstreamCopyright.FindAllStringSubmatch(license, -1) {
			if strings.HasPrefix(attribution[1], strings.TrimSpace(notice)) {
				return true
			}
		}
	}
	if issue := moduleIssue.FindStringSubmatch(leadingComments(header)); issue != nil && sameModule(path.Base(folder), issue[1]) {
		return true
	}
	return sameModule(path.Base(folder), sourceAttribution(moduleMetadata(files, folder+"/index.js")))
}

func copiedModule(files vfs.FS, source *ast.SourceFile, root, file string) bool {
	header := source.Text()[:min(len(source.Text()), generatedHeaderLength)]
	if origin := moduleLink.FindStringSubmatch(strings.TrimSpace(header)); origin != nil {
		return singleScriptExpression(source) && sameModule(strings.TrimSuffix(path.Base(file), ".js"), origin[1])
	}
	if !libraryFolder.MatchString(file) || !fs.ValidPath(file) || strings.ContainsAny(file, ":\\") ||
		!strings.Contains(source.Text(), "module.exports") {
		return false
	}
	const maxModuleDepth = 3
	relative := path.Dir(file)
	for depth := 0; depth < maxModuleDepth && libraryFolder.MatchString(relative); depth++ {
		folder := path.Join(strings.ReplaceAll(root, "\\", "/"), relative)
		if files.FileExists(folder + "/package.json") {
			return false
		}
		if licensedModule(files, folder, header) {
			return true
		}
		relative = path.Dir(relative)
	}
	return false
}

// OpenAPI Generator records paths relative to its output root. Check only
// the file's directory and its parent, and require an exact manifest entry.
func listedOpenAPIOutput(files vfs.FS, root, file string) bool {
	if !fs.ValidPath(file) || strings.ContainsAny(file, ":\\") {
		return false
	}
	manifestIncludes := func(listing, name string) bool {
		for line := range strings.Lines(moduleMetadata(files, listing)) {
			if strings.TrimRight(line, "\r\n") == name {
				return true
			}
		}
		return false
	}
	folder, name := path.Dir(file), path.Base(file)
	const maxDepth = 2
	for depth := 0; depth < maxDepth; depth++ {
		listing := path.Join(strings.ReplaceAll(root, "\\", "/"), folder, ".openapi-generator/FILES")
		if files.FileExists(listing) {
			return manifestIncludes(listing, name)
		}
		if folder == "." {
			break
		}
		name = path.Join(path.Base(folder), name)
		folder = path.Dir(folder)
	}
	return false
}

var thirdPartyDirectory = regexp.MustCompile(`^(?:(?:third|3rd)[-_]?party|vendor(?:ed)?)$`)
var upstreamList = regexp.MustCompile(`(?i)^(?:these |the following )?(?:files|scripts) (?:are )?(?:copied |taken |imported )?from (?:the )?(?:\[[^]]+\]\()?https://github\.com/[\w.-]+/[\w.-]+/?\)?(?: repository)?:$`)

// A third-party directory can also hold local adapters. Require an exact
// entry in the list immediately following its upstream attribution.
func listedThirdPartyFile(files vfs.FS, root, file string) bool {
	folder := path.Dir(file)
	if !thirdPartyDirectory.MatchString(path.Base(folder)) || !fs.ValidPath(file) || strings.ContainsAny(file, ":\\") {
		return false
	}
	readme := path.Join(strings.ReplaceAll(root, "\\", "/"), folder, "README.md")
	name := path.Base(file)
	list := false
	for line := range strings.Lines(moduleMetadata(files, readme)) {
		line = strings.TrimSpace(line)
		if list && (strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ")) {
			if line[2:] == name {
				return true
			}
			continue
		}
		list = upstreamList.MatchString(line)
	}
	return false
}

// Generated service files also import user-provided adapters. Limit this
// exception to the default request template's browser-to-Node fallback.
func generatedRequestFallback(files vfs.FS, source *ast.SourceFile, root, file string, finding *rule.Finding) bool {
	if !strings.HasSuffix(file, "/core/request.ts") || !fs.ValidPath(file) || strings.ContainsAny(file, ":\\") {
		return false
	}
	text := source.Text()
	statement, pos := containingStatement(source, finding)
	if statement == nil || !ast.IsVariableStatement(statement) || !strings.HasPrefix(text[tsx.Start(source, statement):statement.End()], "export const base64 =") {
		return false
	}
	line, rest, ok := strings.Cut(text[pos:], "\n")
	if !ok || strings.TrimSpace(line) != "// @ts-ignore" || !strings.HasPrefix(strings.TrimSpace(rest), "return Buffer.from(str).toString('base64');") ||
		!strings.Contains(text[statement.Pos():pos], "return btoa(str);") || !strings.Contains(text, "export const request = <T>(config: OpenAPIConfig, options: ApiRequestOptions<T>") ||
		!strings.Contains(text, "return new CancelablePromise(async (resolve, reject, onCancel)") {
		return false
	}
	services := moduleMetadata(files, path.Join(strings.ReplaceAll(root, "\\", "/"), path.Dir(path.Dir(file)), "services.gen.ts"))
	return strings.HasPrefix(services, "// This file is auto-generated by @hey-api/openapi-ts") &&
		strings.Contains(services, "import { request as __request } from './core/request';")
}

// A generated barrel can re-export local components as well. Require the
// static SVG template, matching export and exact React namespace import.
func generatedIconImport(files vfs.FS, source *ast.SourceFile, root, file string, finding *rule.Finding) bool {
	if path.Base(path.Dir(file)) != "icons" || !fs.ValidPath(file) || strings.ContainsAny(file, ":\\") {
		return false
	}
	statements := source.Statements.Nodes
	if len(statements) != 5 || !ast.IsImportDeclaration(statements[0]) || !ast.IsInterfaceDeclaration(statements[2]) || !ast.IsVariableStatement(statements[3]) {
		return false
	}
	statement, _ := containingStatement(source, finding)
	if statement != statements[0] {
		return false
	}
	text := source.Text()
	name := strings.TrimSuffix(path.Base(file), ".tsx")
	if text[tsx.Start(source, statement):statement.End()] != "import * as React from 'react';" ||
		!strings.Contains(text, "extends SVGProps<SVGSVGElement>") || !strings.Contains(text, "export const "+name+": FC<Props> = (") ||
		!strings.Contains(text, "<svg") || !strings.HasSuffix(strings.TrimSpace(text), name+".displayName = '"+name+"';") {
		return false
	}
	index := moduleMetadata(files, path.Join(strings.ReplaceAll(root, "\\", "/"), path.Dir(file), "index.ts"))
	comments := leadingComments(index)
	return strings.Contains(comments, "auto-generated by") && strings.Contains(comments, "generate-icons") &&
		strings.Contains(comments, "do not edit") && strings.Contains(index, "\nexport { "+name+" } from './"+name+"';")
}

var releasePath = regexp.MustCompile(`(?:^|/)vendor/([a-zA-Z]+)([0-9]+)/(.+\.js)$`)
var releaseBanner = regexp.MustCompile(`^// (\w+), copyright \(c\) by [^\n]+\n// Distributed under an? [\w.-]+ license: https?://([\w-]+)\.[\w.-]+/LICENSE\b`)
var coreVersion = regexp.MustCompile(`\b(\w+)\.version = "([0-9]+)\.[0-9]+\.[0-9]+";\s*return (\w+);\s*\}\)(?:\(\))?;?$`)

func isReleaseCorePath(file string) bool {
	release := releasePath.FindStringSubmatch(file)
	return release != nil && release[3] == "lib/"+release[1]+".js"
}

// A version folder can contain local extensions. Only trust an intact library
// wrapper whose exported name, release and entry path agree.
func versionedScript(source *ast.SourceFile, release []string) bool {
	if !singleScriptExpression(source) {
		return false
	}
	name, major, entry := release[1], release[2], release[3]
	statements := source.Statements.Nodes
	expression := ast.SkipParentheses(statements[len(statements)-1].Expression())
	// Older cores assign their wrapper to window. Never include a joined
	// expression after the call, even if it shares the same statement.
	if entry == "lib/"+name+".js" && ast.IsAssignmentExpression(expression, true) {
		expression = ast.SkipParentheses(expression.AsBinaryExpression().Right)
	}
	if !ast.IsCallExpression(expression) {
		return false
	}
	text := strings.TrimSpace(source.Text())
	header := text[:min(len(text), generatedHeaderLength)]
	license := releaseBanner.FindStringSubmatch(header)
	licensed := license != nil && strings.EqualFold(license[1], name) && strings.EqualFold(license[2], name)
	if entry == "lib/"+name+".js" {
		version := coreVersion.FindStringSubmatch(text[max(0, len(text)-generatedHeaderLength):])
		if version == nil {
			return false
		}
		global := version[1]
		if !strings.EqualFold(global, name) || version[2] != major || version[3] != global {
			return false
		}
		return licensed && strings.Contains(header, "."+global+" = mod();") ||
			strings.HasPrefix(header, "// "+global+" version "+major+".") && strings.Contains(header, "window."+global+" = (function()")
	}
	if !licensed {
		return false
	}
	wrapper := source.Text()[tsx.Start(source, source.Statements.Nodes[0]):]
	header = wrapper[:min(len(wrapper), generatedHeaderLength)]
	if !strings.HasPrefix(header, "(function(mod)") || !strings.Contains(header, "define.amd") || !strings.Contains(header, ")(function("+license[1]+")") {
		return false
	}
	item := strings.TrimSuffix(path.Base(entry), ".js")
	switch entry {
	case "mode/" + item + "/" + item + ".js":
		return strings.Contains(header, `mod(require("../../lib/`+name+`")`) && strings.Contains(text, license[1]+`.defineMode("`+item+`",`)
	case "keymap/" + item + ".js":
		return strings.Contains(header, `mod(require("../lib/`+name+`")`) && strings.Contains(text, license[1]+".keyMap."+item+" =")
	}
	return false
}

var globalLoader = regexp.MustCompile(`^/\*! \d+\.\d+\.\d+ \*/\s+var (\w+);\s+if \(typeof window === 'undefined'\) window = \{\};\s+\(function \(\) \{\s+var require;\s+require=`)

func distributedScript(source *ast.SourceFile, file string) bool {
	if !strings.HasSuffix(file, ".js") || !(strings.HasPrefix(file, "vendor/") || strings.Contains(file, "/vendor/")) {
		return false
	}
	if release := releasePath.FindStringSubmatch(file); release != nil {
		return versionedScript(source, release)
	}
	text := strings.TrimSpace(source.Text())
	header := text[:min(len(text), generatedHeaderLength)]
	name := strings.TrimSuffix(path.Base(file), ".js")
	loader := globalLoader.FindStringSubmatch(header)
	if loader == nil || len(source.Statements.Nodes) != 3 || !strings.Contains(header, "[0].call(") ||
		!browserifyModules.MatchString(header) || !strings.EqualFold(loader[1], name) || path.Base(path.Dir(file)) != name {
		return false
	}
	wrapper := source.Statements.Nodes[2]
	if !ast.IsExpressionStatement(wrapper) || !ast.IsCallExpression(ast.SkipParentheses(wrapper.Expression())) {
		return false
	}
	tail, ok := strings.CutSuffix(text[max(0, len(text)-generatedHeaderLength):], "}());")
	return ok && strings.Contains(tail, loader[1]+" = require('"+name+"')."+loader[1]+";") &&
		strings.HasSuffix(strings.TrimSpace(tail), "exports."+loader[1]+" = "+loader[1]+";")
}

var modeRegistration = regexp.MustCompile(`^(\w+)\.defineMode\("([\w-]+)",\s*function\(`)

// Older language modes predate the licensed wrapper. Check the registered
// mode against its release manifest only when contextualizing that statement.
func legacyMode(files vfs.FS, source *ast.SourceFile, root, file string, finding *rule.Finding) bool {
	if files == nil || root == "" || !strings.Contains(file, "/mode/") || !fs.ValidPath(file) || strings.ContainsAny(file, ":\\") {
		return false
	}
	release := releasePath.FindStringSubmatch(file)
	if release == nil {
		return false
	}
	statement, _ := containingStatement(source, finding)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return false
	}
	call := ast.SkipParentheses(statement.Expression())
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) || call.Expression().Name().Text() != "defineMode" {
		return false
	}
	body := tsx.Text(source, call)
	mode := modeRegistration.FindStringSubmatch(body)
	if mode == nil || !strings.EqualFold(mode[1], release[1]) || release[3] != "mode/"+mode[2]+"/"+mode[2]+".js" ||
		!strings.Contains(body, "startState:") || !strings.Contains(body, "token:") || !strings.Contains(source.Text(), mode[1]+".defineMIME(") {
		return false
	}
	var manifest struct {
		Name, Version, Main string
		Repository          struct{ URL string }
	}
	folder := strings.TrimSuffix(file, release[3])
	metadata := pinnedMetadata(files, path.Join(strings.ReplaceAll(root, "\\", "/"), folder, "package.json"))
	return metadata != "" && json.Unmarshal([]byte(metadata), &manifest) == nil &&
		manifest.Name == release[1] && strings.HasPrefix(manifest.Version, release[2]+".") && manifest.Main == "lib/"+manifest.Name+".js" &&
		strings.HasPrefix(manifest.Repository.URL, "https://github.com/") && strings.EqualFold(path.Base(manifest.Repository.URL), manifest.Name+".git")
}

// A concatenated plugin build has separately licensed extensions. Match
// only the wrapper immediately following a matching extension banner.
func pluginBundleStatement(source *ast.SourceFile, file string, finding *rule.Finding) bool {
	base, ok := strings.CutSuffix(path.Base(file), "-all.js")
	if !ok || !strings.HasPrefix(base, "jquery.") {
		return false
	}
	text := source.Text()
	first := leadingComments(text[:min(len(text), generatedHeaderLength)])
	version := jqueryRelease.FindString(first)
	if version == "" || !strings.HasPrefix(first, "/*!") || !strings.Contains(first, base+".js") ||
		!strings.Contains(first, "Copyright") || !strings.Contains(first, "license") {
		return false
	}
	statement, _ := containingStatement(source, finding)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return false
	}
	call := statement.Expression()
	if ast.IsParenthesizedExpression(call) {
		call = call.Expression()
	}
	if !ast.IsCallExpression(call) || !ast.IsFunctionExpression(call.Expression()) {
		return false
	}
	args := tsx.Arguments(call)
	if len(args) == 0 || !ast.IsIdentifier(args[0]) || args[0].Text() != "jQuery" {
		return false
	}
	start := statement.Pos()
	statements := source.Statements.Nodes
	if index := slices.Index(statements, statement); index > 0 && ast.IsEmptyStatement(statements[index-1]) {
		start = statements[index-1].Pos()
	}
	banner := leadingComments(text[start:tsx.Start(source, statement)])
	return strings.HasPrefix(strings.TrimSpace(banner), "/*!") && strings.Contains(banner, base+".") &&
		strings.Contains(banner, "Copyright") && strings.Contains(banner, "license") && jqueryRelease.FindString(banner) == version
}

// A link to a library alone can also document a local adaptation. Keep local
// variables visible even inside an attributed Element emitter mixin.
var elementEmitterLink = regexp.MustCompile(`^//\s*https://github\.com/ElemeFE/element/blob/[^/\s]+/src/mixins/emitter\.js\s*$`)

func elementEmitterVariable(source *ast.SourceFile, finding *rule.Finding) bool {
	text := source.Text()
	statements := source.Statements.Nodes
	if len(text) > generatedHeaderLength || len(statements) != 2 ||
		!ast.IsFunctionDeclaration(statements[0]) || statements[0].Name() == nil || statements[0].Name().Text() != "broadcast" ||
		!ast.IsExportAssignment(statements[1]) || !elementEmitterLink.MatchString(leadingComments(text)) {
		return false
	}
	statement, pos := containingStatement(source, finding)
	if statement == nil || !strings.Contains(text, "child.$emit.apply(") || !strings.Contains(text, "parent.$emit.apply(") ||
		!strings.Contains(text, "broadcast.call(this,") {
		return false
	}
	line, _, _ := strings.Cut(text[pos:], "\n")
	switch strings.TrimSuffix(strings.TrimSpace(line), ";") {
	case "var name = child.$options.name", "var name = child.$options.componentName":
		return statement == statements[0]
	case "var parent = this.$parent || this.$root", "var name = parent.$options.name", "var name = parent.$options.componentName":
		return statement == statements[1]
	}
	return false
}

var swcVisitorOrigin = regexp.MustCompile(`(?i)\bimplementation of[\s*]+https://github\.com/swc-project/swc/blob/[^/\s]+/packages/core/src/Visitor\.ts(?:\s|$)`)

// The upstream visitor exposes a method per syntax kind. Splitting that
// interface would break subclasses even when only a few methods are overridden.
func attributedSWCVisitor(source *ast.SourceFile, finding *rule.Finding) bool {
	statements := source.Statements.Nodes
	if len(statements) != 2 || !ast.IsImportDeclaration(statements[0]) || !ast.IsClassDeclaration(statements[1]) {
		return false
	}
	module := statements[0].AsImportDeclaration().ModuleSpecifier
	class := statements[1]
	if !ast.IsStringLiteral(module) || module.Text() != "@swc/types" || class.Name() == nil || class.Name().Text() != "Visitor" {
		return false
	}
	header := leadingComments(source.Text()[:min(len(source.Text()), generatedHeaderLength)])
	if !swcVisitorOrigin.MatchString(header) {
		return false
	}
	_, pos := containingStatement(source, finding)
	if tsx.Start(source, class.Name()) != pos {
		return false
	}
	for _, member := range class.Members() {
		if !ast.IsMethodDeclaration(member) || !ast.IsIdentifier(member.Name()) || !strings.HasPrefix(member.Name().Text(), "visit") {
			return false
		}
	}
	return len(class.Members()) > 0
}

// Limit the exception to the standard loader itself. Initialization and
// callbacks following it are still application code.
func metrikaLoader(source *ast.SourceFile, finding *rule.Finding) bool {
	statements := source.Statements.Nodes
	if len(statements) == 0 || statements[0].End() > generatedHeaderLength || !ast.IsExpressionStatement(statements[0]) {
		return false
	}
	call := statements[0].Expression()
	if !ast.IsCallExpression(call) || !ast.IsParenthesizedExpression(call.Expression()) {
		return false
	}
	loader := call.Expression().Expression()
	args := tsx.Arguments(call)
	if !ast.IsFunctionExpression(loader) || len(args) != 5 ||
		!ast.IsIdentifier(args[0]) || args[0].Text() != "window" || !ast.IsIdentifier(args[1]) || args[1].Text() != "document" ||
		!ast.IsStringLiteral(args[2]) || args[2].Text() != "script" || !ast.IsStringLiteral(args[3]) || args[3].Text() != "https://mc.yandex.ru/metrika/tag.js" ||
		!ast.IsStringLiteral(args[4]) || args[4].Text() != "ym" {
		return false
	}
	_, pos := containingStatement(source, finding)
	if tsx.Start(source, loader) != pos {
		return false
	}
	const queue = "function(m,e,t,r,i,k,a){m[i]=m[i]||function(){(m[i].a=m[i].a||[]).push(arguments)};"
	const inject = "m[i].l=1*new Date();k=e.createElement(t),a=e.getElementsByTagName(t)[0],k.async=1,k.src=r,a.parentNode.insertBefore(k,a)}"
	body, ok := strings.CutPrefix(tsx.Text(source, loader), queue)
	return ok && strings.TrimSpace(body) == inject
}

// The file-only cache must not inherit decisions based on neighbouring files.
func withModuleReason(finding *rule.Finding, reason string) *rule.Finding {
	updated := *finding
	updated.Object = *finding.Object.Clone()
	return updated.Set("contextualReason", reason)
}

func ContextualizeVendoredModule(files vfs.FS, source *ast.SourceFile, root, file string, findings []*rule.Finding) {
	extension := path.Ext(file)
	if len(findings) == 0 || (extension != ".ts" && extension != ".js" && extension != ".tsx") {
		return
	}
	reason := ""
	listed := false
	missingManifest := false
	checkedCopy := false
	distributed := sync.OnceValue(func() bool { return distributedScript(source, file) })
	wrapped := sync.OnceValue(func() bool { return lineWrappedBundle(source) })
	patched := sync.OnceValue(func() bool { return patchedDependency(files, root, file, source.Text()) })
	pinned := sync.OnceValue(func() bool {
		return pinnedLibrary(files, root, file, false)
	})
	licensed := sync.OnceValue(func() bool {
		header := leadingComments(source.Text()[:min(len(source.Text()), generatedHeaderLength)])
		return strings.Contains(header, "Copyright") && strings.Contains(header, "Licensed to the ") &&
			strings.Contains(header, "contributor license agreements") && pinnedLibrary(files, root, file, true)
	})
	for index, finding := range findings {
		if finding.String("contextualReason") != "" {
			continue
		}
		if extension == ".ts" {
			switch finding.RuleID() {
			case "large-class":
				if attributedSWCVisitor(source, finding) {
					findings[index] = withModuleReason(finding, "This class follows the upstream SWC visitor interface. Check subclass overrides before changing the visitor API.")
					continue
				}
			case "explicit-any":
				statement, pos := containingStatement(source, finding)
				if statement != nil && ast.IsFunctionDeclaration(statement) && tsx.Start(source, statement) == pos && statement.Type() != nil &&
					statement.Type().Kind == ast.KindTypePredicate && pinned() {
					findings[index] = withModuleReason(finding, "This type guard belongs to a separately pinned dependency inside an upstream copy. Review changes at its source.")
				}
				continue
			case "large-module", "long-parameter-list", "deep-control-flow", "high-branch-complexity", "double-type-assertion":
				if licensed() {
					findings[index] = withModuleReason(finding, "This licensed module has a matching upstream revision. Check for local changes before editing the copy.")
				}
				continue
			}
		}
		switch finding.RuleID() {
		case "ts-suppression-without-reason":
			if generatedRequestFallback(files, source, root, file, finding) {
				findings[index] = withModuleReason(finding, "This suppression belongs to the generated OpenAPI request helper. Review its template.")
			}
			continue
		case "unused-import", "large-class":
			if extension == ".tsx" && finding.RuleID() == "unused-import" && generatedIconImport(files, source, root, file, finding) {
				findings[index] = withModuleReason(finding, "This React import belongs to an icon template listed in a generated index. Review the generator.")
			}
			if extension != ".ts" || missingManifest {
				continue
			}
			if reason == "" && !listedOpenAPIOutput(files, root, file) {
				missingManifest = true
				continue
			}
			reason = "OpenAPI Generator lists this file as generated. Review the generator or original schema."
		case "deep-control-flow", "high-branch-complexity", "long-parameter-list", "deprecated-node-api", "unused-local-variable",
			"unused-local-function", "var-declaration":
			if extension != ".js" {
				continue
			}
			if finding.RuleID() == "var-declaration" && elementEmitterVariable(source, finding) {
				findings[index] = withModuleReason(finding, "This declaration matches the linked Element emitter mixin. Check whether to preserve its upstream style.")
				continue
			}
			if finding.RuleID() == "long-parameter-list" && metrikaLoader(source, finding) {
				findings[index] = withModuleReason(finding, "This is the standard Yandex Metrika loader. Update the supplied snippet as a unit.")
				continue
			}
			complexity := finding.RuleID() == "deep-control-flow" || finding.RuleID() == "high-branch-complexity" || finding.RuleID() == "long-parameter-list"
			if complexity && wrapped() && compactFunctionLine(source, finding.Line()-1) {
				findings[index] = withModuleReason(finding, "This function appears in line-wrapped minified code. Check the original source before editing a bundle.")
				continue
			}
			if complexity && (distributed() || patched() || legacyMode(files, source, root, file, finding)) {
				findings[index] = withModuleReason(finding, "This code belongs to a distributed library release. Check for local changes before editing the copy.")
				continue
			}
			if pluginBundleStatement(source, file, finding) {
				findings[index] = withModuleReason(finding, "This wrapper belongs to a versioned jQuery plugin bundle. Review the distributed source.")
				continue
			}
			requiresList := finding.RuleID() == "unused-local-function" || finding.RuleID() == "var-declaration"
			if requiresList && !thirdPartyDirectory.MatchString(path.Base(path.Dir(file))) {
				continue
			}
			if !checkedCopy {
				checkedCopy = true
				listed = listedThirdPartyFile(files, root, file)
				switch {
				case listed:
					reason = "The directory README lists this file as copied from an upstream repository. Check local changes before editing it."
				case copiedModule(files, source, root, file):
					reason = "This CommonJS module appears to come from an upstream library. Check local changes before editing the copy."
				}
			}
			if reason == "" || (!listed && requiresList) {
				continue
			}
		default:
			continue
		}
		findings[index] = withModuleReason(finding, reason)
	}
}
