package quality

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A comment above a suppression usually describes the code. Only one that talks about types explains the suppression.
// `@ts-ignore` itself is a directive in code that was commented out.
var typeProblemWords = jsre.MustCompile(`(?<!@)\b(?:typings?|typescript|tsc|ts-ignore|ts-expect-error|types? (?:errors?|definitions?|declarations?|inference|mismatch(?:es)?|(?:is|are) (?:wrong|missing|incorrect|incomplete|outdated)))\b`, "i")

// A lint directive names rules such as `@typescript-eslint/ban-ts-comment`, which says nothing about the type problem.
var lintDirectiveComment = jsre.MustCompile(`^\/[/*]+\s*(?:eslint|oxlint|biome|prettier|tslint)\b`, "")

var (
	unexportedType   = jsre.MustCompile(`\b(?:enum|type|interface) is not exported\b`, "i")
	taskComment      = jsre.MustCompile(`^\/[/*]+\s*@?(?:TODO|FIXME)\b`, "i")
	untypedModule    = jsre.MustCompile(`\b([\w-]+)\s+(?:typ(?:e)?able|is untyped)\b`, "i")
	missingTypeInput = jsre.MustCompile(`\bno (?:file|module|source) to type[- ]?check\b`, "i")
	fileSeparator    = jsre.MustCompile(`[^\w$.-]+`, "")
	apiProblem       = jsre.MustCompile(`\b(?:(?:event|method|property|parameter|overload) is (?:not supported|unsupported)|type needs? to (?:be )?changed?|migrate \w+ type)\b`, "i")
	missingMember    = jsre.MustCompile(`\b(?:is|are|appears? to be) missing\b`, "i")
	wordSeparator    = jsre.MustCompile(`[^\w$]+`, "")
)

func importPathOnLine(sourceFile *ast.SourceFile, line int) string {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) && tsx.ECMALine(sourceFile, tsx.Start(sourceFile, statement)) == line {
			if module := statement.ModuleSpecifier(); ast.IsStringLiteral(module) {
				return module.Text()
			}
		}
	}
	return ""
}

// A missing value could be a runtime issue. Require the note to name a member accessed on the suppressed line.
func taskExplainsSuppression(sourceFile *ast.SourceFile, position int, text string) bool {
	if !taskComment.Test(text) {
		return false
	}
	if apiProblem.Test(text) {
		return true
	}
	starts := sourceFile.ECMALineMap()
	next := tsx.ECMALine(sourceFile, position) + 1
	if next >= len(starts) {
		return false
	}
	if match := untypedModule.Exec(text); match != nil {
		name, _ := match.Group(1)
		return slices.Contains(strings.Split(importPathOnLine(sourceFile, next), "/"), name)
	}
	if !missingMember.Test(text) {
		return false
	}
	end := len(sourceFile.Text())
	if next+1 < len(starts) {
		end = int(starts[next+1])
	}
	return accessesNamedMember(sourceFile, int(starts[next]), end, wordSeparator.Split(text))
}

func accessesNamedMember(sourceFile *ast.SourceFile, start, end int, words []string) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if node.End() <= start || node.Pos() >= end {
			return false
		}
		// A property access ends at its name, even when its receiver starts on an earlier line.
		if ast.IsPropertyAccessExpression(node) && node.End() <= end {
			if name := node.Name().Text(); name != "" && slices.Contains(words, name) {
				return true
			}
		}
		return node.ForEachChild(visit)
	}
	return sourceFile.AsNode().ForEachChild(visit)
}

// hasTypeReasonAbove reads the comment lines that end right above comments[index], up to the first line of code or
// blank line.
func hasTypeReasonAbove(sourceFile *ast.SourceFile, comments []ast.CommentRange, index int, directive string) bool {
	var missingFile string
	for current := index; current > 0; current-- {
		above := comments[current-1]
		if !startsItsLine(sourceFile, comments[current].Pos()) || !startsItsLine(sourceFile, above.Pos()) ||
			tsx.ECMALine(sourceFile, above.End()) != tsx.ECMALine(sourceFile, comments[current].Pos())-1 {
			return false
		}
		text := sourceFile.Text()[above.Pos():above.End()]
		if _, _, isSuppression := suppressionReason(text); isSuppression {
			return false
		}
		if !lintDirectiveComment.Test(text) && (typeProblemWords.Test(text) || unexportedType.Test(text)) {
			return true
		}
		// A generated file can be named before the sentence explaining its absence.
		if current == index && directive != "nocheck" && missingTypeInput.Test(text) {
			module := importPathOnLine(sourceFile, tsx.ECMALine(sourceFile, comments[index].End())+1)
			missingFile = module[strings.LastIndexByte(module, '/')+1:]
		}
		if missingFile != "" && slices.Contains(fileSeparator.Split(text), missingFile) {
			return true
		}
		if current == index && directive != "nocheck" && taskExplainsSuppression(sourceFile, comments[index].End(), text) {
			return true
		}
	}
	return false
}

func startsItsLine(sourceFile *ast.SourceFile, position int) bool {
	lineStart := int(sourceFile.ECMALineMap()[tsx.ECMALine(sourceFile, position)])
	return jskit.Trim(sourceFile.Text()[lineStart:position]) == ""
}
