package analysis

import (
	"io/fs"
	"path"
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	libraryFolder     = regexp.MustCompile(`(?:^|/)(?:libs|vendor|third[-_]party)/`)
	moduleOrigin      = regexp.MustCompile(`(?m)^//\s*Source:\s+https://github\.com/[\w.-]+/([\w.-]+)/?\s*$`)
	moduleIssue       = regexp.MustCompile(`https://github\.com/[\w.-]+/([\w.-]+)/issues/\d+`)
	upstreamCopyright = regexp.MustCompile(`(?i)\b(?:originating|derived|copied|taken) from\s+(?:the\s+)?https?://[\w.-]+/[\w./-]+(?:\s+repository)?[:.]?[\s"']+Copyright ([^\r\n]+)`)
	moduleLink        = regexp.MustCompile(`^//\s*https://github\.com/[\w.-]+/([\w.-]+)/blob/[^/\s]+/index\.js\s+module\.exports\s*=`)
)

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

func ContextualizeVendoredModule(files vfs.FS, source *ast.SourceFile, root, file string, findings []*rule.Finding) {
	extension := path.Ext(file)
	if extension != ".ts" && extension != ".js" {
		return
	}
	reason := ""
	listed := false
	for index, finding := range findings {
		if finding.String("contextualReason") != "" {
			continue
		}
		switch finding.RuleID() {
		case "unused-import", "large-class":
			if extension != ".ts" {
				continue
			}
			if reason == "" && !listedOpenAPIOutput(files, root, file) {
				return
			}
			reason = "OpenAPI Generator lists this file as generated. Review the generator or original schema."
		case "deep-control-flow", "high-branch-complexity", "long-parameter-list", "deprecated-node-api", "unused-local-variable",
			"unused-local-function", "var-declaration":
			if extension != ".js" {
				continue
			}
			requiresList := finding.RuleID() == "unused-local-function" || finding.RuleID() == "var-declaration"
			if requiresList && !thirdPartyDirectory.MatchString(path.Base(path.Dir(file))) {
				continue
			}
			if reason == "" {
				listed = listedThirdPartyFile(files, root, file)
				switch {
				case listed:
					reason = "The directory README lists this file as copied from an upstream repository. Check local changes before editing it."
				case copiedModule(files, source, root, file):
					reason = "This CommonJS module appears to come from an upstream library. Check local changes before editing the copy."
				default:
					return
				}
			}
			if !listed && requiresList {
				continue
			}
		default:
			continue
		}
		// The file-only cache must not inherit decisions based on neighbouring files.
		updated := *finding
		updated.Object = *finding.Object.Clone()
		findings[index] = updated.Set("contextualReason", reason)
	}
}
