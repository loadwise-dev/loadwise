package analysis

import (
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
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
	const maxBytes = 64 * 1024
	if info := files.Stat(name); info == nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return ""
	}
	if strings.ReplaceAll(files.Realpath(name), "\\", "/") != name {
		return ""
	}
	text, _ := files.ReadFile(name)
	return text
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
