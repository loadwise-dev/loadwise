package maint

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
)

// How a new shared module is named and which file header it repeats.

var (
	scriptFileName    = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")
	camelStem         = jsre.MustCompile(`^[a-z][a-z\d]*[A-Z][A-Za-z\d]*$`, "")
	separatedStem     = jsre.MustCompile(`[-_]`, "")
	upperLetter       = jsre.MustCompile(`[A-Z]`, "g")
	compilerDirective = jsre.MustCompile(
		`@ts-(?:no)?check\b|@ts-(?:ignore|expect-error)\b|@jsx(?:frag|importsource|runtime)?\b|^\/\/\/\s*<(?:reference|amd-)\b`, "im")
	toolingDirective = jsre.MustCompile(
		`^(?:(?:eslint|oxlint)-(?:disable(?:-next-line|-line)?|enable)|eslint(?:-env)?|prettier-ignore(?:-start|-end)?|@(?:no)?(?:prettier|format))(?=\s|$)`, "")
	directiveRationale = jsre.MustCompile(`\s-{2,}\s+\S`, "")
	licenseMarker      = jsre.MustCompile(`(?:SPDX-License-Identifier\s*:|@license\b|\bcopyright\b)`, "i")
	commentDelimiters  = jsre.MustCompile(`^(?:\/\/|\/\*+)|\*\/$`, "g")
	commentStar        = jsre.MustCompile(`^\*\s*`, "")
	blankLineBetween   = jsre.MustCompile(`\n[^\S\n]*\n`, "")
	shebangLine        = jsre.MustCompile(`^#![^\r\n]*`, "")
)

func moduleStem(helper string, neighbors []string) string {
	camel, separated := false, false
	for _, name := range neighbors {
		if !scriptFileName.Test(name) {
			continue
		}
		stem, _, _ := strings.Cut(name, ".")
		camel = camel || camelStem.Test(stem)
		separated = separated || separatedStem.Test(stem)
	}
	if camel && !separated {
		return helper
	}
	return upperLetter.Replace(helper, func(match *jsre.Match) string { return "-" + jskit.ToLowerCase(match.Groups[0]) })
}

// occupiedModuleName is the first neighbor named like the stem, "" (undefined) for none.
func occupiedModuleName(stem string, neighbors []string) string {
	lower := jskit.ToLowerCase(stem)
	for _, name := range neighbors {
		neighbor := jskit.ToLowerCase(name)
		if neighbor == lower || strings.HasPrefix(neighbor, lower+".") {
			return name
		}
	}
	return ""
}

func claimedModuleNames(folder string, claimed []string) []string {
	var names []string
	lowerFolder := jskit.ToLowerCase(folder)
	for _, file := range claimed {
		if jskit.ToLowerCase(nodepath.Posix.Dirname(file)) == lowerFolder {
			names = append(names, nodepath.Posix.Basename(file))
		}
	}
	return names
}

func commentLines(comment string) []string {
	var lines []string
	for line := range strings.SplitSeq(commentDelimiters.Replace(comment, func(*jsre.Match) string { return "" }), "\n") {
		line = commentStar.Replace(jskit.Trim(line), func(*jsre.Match) string { return "" })
		if line != "" {
			lines = append(lines, line)
		}
	}
	return lines
}

// explainsDirective: the line of a tooling comment holds more than a bare directive.
func explainsDirective(line string) bool {
	return !toolingDirective.Test(line) || directiveRationale.Test(line)
}

// leadingLicense is the file's leading license notice, "" for none; ok is false (undefined) when a directive comment
// makes the notice ambiguous.
func leadingLicense(source *ast.SourceFile) (string, bool) {
	text := source.Text()
	start := 0
	if shebang := shebangLine.Exec(text); shebang != nil {
		start = len(shebang.Groups[0])
	}
	var groups, group []string
	previousEnd := start
	ambiguousDirective := false
	for comment := range scanner.GetLeadingCommentRanges(&ast.NodeFactory{}, text, start) {
		if blankLineBetween.Test(text[previousEnd:comment.Pos()]) {
			if len(group) > 0 {
				groups = append(groups, strings.Join(group, "\n"))
			}
			group = nil
		}
		content := text[comment.Pos():comment.End()]
		lines := commentLines(content)
		includesToolingDirective := false
		for _, line := range lines {
			if toolingDirective.Test(line) {
				includesToolingDirective = true
				break
			}
		}
		if compilerDirective.Test(content) || includesToolingDirective {
			// Keep extraction manual when ignoring this comment could also discard notice text.
			if licenseMarker.Test(content) {
				return "", false
			}
			if includesToolingDirective && slices.ContainsFunc(lines, explainsDirective) {
				ambiguousDirective = true
			}
		} else {
			group = append(group, content)
		}
		previousEnd = comment.End()
	}
	if len(group) > 0 {
		groups = append(groups, strings.Join(group, "\n"))
	}
	firstNotice := -1
	for index, entry := range groups {
		if licenseMarker.Test(entry) {
			firstNotice = index
			break
		}
	}
	if firstNotice < 0 {
		return "", true
	}
	if ambiguousDirective {
		return "", false
	}
	// Later preamble paragraphs may continue the notice without another marker.
	return strings.ReplaceAll(strings.Join(groups[firstNotice:], "\n\n"), "\r\n", "\n"), true
}

// sharedLicense is the header a new module repeats: reused only when all of the code being moved carries the same
// notice. ok is false when it cannot be decided.
func sharedLicense(sources []*ast.SourceFile) (string, bool) {
	header, ok := leadingLicense(sources[0])
	if !ok {
		return "", false
	}
	for _, source := range sources[1:] {
		if other, otherOK := leadingLicense(source); !otherOK || other != header {
			return "", false
		}
	}
	if header == "" {
		return "", true
	}
	newline := newlineOf(sources[0].Text())
	return strings.ReplaceAll(header, "\n", newline) + newline + newline, true
}
