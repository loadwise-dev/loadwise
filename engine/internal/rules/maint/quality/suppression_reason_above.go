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
// `@ts-ignore` itself is a directive in code that was commented out. "Fix TS errors" says no more than the suppression.
var typeProblemWords = jsre.MustCompile(`(?<!@)\b(?:typings?|untyped|inferring|typescript|tsc|ts-ignore|ts-expect-error|types? (?:errors?|definitions?|declarations?|inference|mismatch(?:es)?|(?:is|are) (?:wrong|missing|incorrect|incomplete|outdated))|(?:is not assignable to|does not exist on type|implicitly has an? ['"]?any['"]? type|object is possibly)|TS\d{4,5}|TS (?:errors?(?=\s+[\w(\/])|incorrectly|wrongly|does(?: not|n't)|can(?:not|'t)|won't|fails|infers|complains|thinks))\b`, "i")

// A lint directive names rules such as `@typescript-eslint/ban-ts-comment`, which says nothing about the type problem.
var lintDirectiveComment = jsre.MustCompile(`^\/[/*]+\s*(?:eslint|oxlint|biome|prettier|tslint)\b`, "")

// Other ways to say that the declarations are wrong or absent, or that the code breaks a type on purpose.
var typeGapWords = jsre.MustCompile(`\b(?:lacks?|without|has no|have no|no|missing) (?:proper |correct |official )?(?:types?|typings?)\b(?!\s*=)|@types\/|\btypes? (?:is |are )?not (?:yet )?(?:exported|compatible|available|up to date)\b|\bnot (?:exist )?(?:in|part of) (?:the )?(?:interface|types?|public api|official api)\b|\b(?:private|protected|read-?only|internal) (?:member|method|property|field|api)\b|\b(?:suppress(?:es)?|ignore|silence) (?:this|the) (?:type )?error\b|\bremove (?:the|this) (?:ts-)?(?:ignore|nocheck|expect-error)\b|\bcannot assign to\b|\bexcessively deep\b|\brefine types?\b|\btype this file\b|\bundocumented\b|\bdisabl(?:e|ed|ing) (?:TS|TypeScript|type[- ]?check(?:s|ing)?)(?: here)?,? (?:since(?! v?\d)|because|due to)\b`, "i")

// A note such as `TODO: resolve ts-ignore` repeats that there is a suppression without saying why.
var bareSuppressionTask = jsre.MustCompile(`^\/[/*]+\s*@?(?:TODO|FIXME)\b[\s:]*(?:resolve|fix|remove|address)\s+(?:the |this )?@?ts-[\w-]+[\s.*/]*$`, "i")

// maxReasonDistance keeps a reason inside the suppressed expression near its directive.
const maxReasonDistance = 3

func mentionsTypeProblem(text string) bool {
	return typeProblemWords.Test(text) || typeGapWords.Test(text)
}

var (
	unexportedType   = jsre.MustCompile(`\b(?:enum|type|interface) is not exported\b`, "i")
	taskComment      = jsre.MustCompile(`^\/[/*]+\s*@?(?:TODO|FIXME)\b`, "i")
	typingTask       = jsre.MustCompile(`^\/[/*]+\s*@?(?:TODO|FIXME)\b\W*(?:\([^)]*\)\W*)?(?:(?:fix|add|correct|improve)\s+)?(?:type|types|typing|typings)(?:[\s.:,!]|$)`, "i")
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
	if typingTask.Test(text) || apiProblem.Test(text) {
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
// blank line. A blank line before a documentation comment does not end them: that block belongs to the declaration.
func hasTypeReasonAbove(sourceFile *ast.SourceFile, comments []ast.CommentRange, index int, directive string) bool {
	var missingFile string
	// Lint directives between a note and the suppression say nothing, so the note is still the one right above.
	onlyLintBelow := true
	for current := index; current > 0; current-- {
		above := comments[current-1]
		if !startsItsLine(sourceFile, comments[current].Pos()) || !startsItsLine(sourceFile, above.Pos()) ||
			!endsRightAbove(sourceFile, above, comments[current]) {
			return false
		}
		text := sourceFile.Text()[above.Pos():above.End()]
		if _, _, isSuppression := suppressionReason(text); isSuppression {
			return false
		}
		if explainsBannedComment(text) || !lintDirectiveComment.Test(text) && (mentionsTypeProblem(text) || unexportedType.Test(text)) {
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
		if onlyLintBelow && directive != "nocheck" && taskExplainsSuppression(sourceFile, comments[index].End(), text) {
			return true
		}
		onlyLintBelow = onlyLintBelow && lintDirectiveComment.Test(text)
	}
	return false
}

var lintReason = jsre.MustCompile(`\s--+\s+(\S.*)$`, "s")

// explainsBannedComment is a lint directive that allows the suppression below it, or that calls the code untyped, and
// says why after two dashes.
func explainsBannedComment(text string) bool {
	if !lintDirectiveComment.Test(text) {
		return false
	}
	match := lintReason.Exec(text)
	if match == nil {
		return false
	}
	reason, _ := match.Group(1)
	return word.Test(reason) && (strings.Contains(text[:len(text)-len(reason)], "ban-ts-comment") || typeProblemWords.Test(reason))
}

// hasTypeReasonBelow is whether a comment on the next line, at the end of the suppressed line or further inside the
// suppressed statement goes on to explain the suppression.
func hasTypeReasonBelow(sourceFile *ast.SourceFile, comments []ast.CommentRange, index int) bool {
	if !startsItsLine(sourceFile, comments[index].Pos()) {
		return false
	}
	end := comments[index].End()
	directiveLine := tsx.ECMALine(sourceFile, end)
	for _, below := range comments[index+1:] {
		distance := tsx.ECMALine(sourceFile, below.Pos()) - directiveLine
		text := sourceFile.Text()[below.Pos():below.End()]
		if _, _, isSuppression := suppressionReason(text); isSuppression || distance > maxReasonDistance {
			return false
		}
		// A statement end or a blank line in between puts the comment outside the suppressed statement.
		if between := strings.ReplaceAll(sourceFile.Text()[end:below.Pos()], "\r", ""); strings.Contains(between, ";\n") || strings.Contains(between, "\n\n") {
			return false
		}
		if distance > 0 && !lintDirectiveComment.Test(text) && !bareSuppressionTask.Test(text) && mentionsTypeProblem(text) {
			return true
		}
	}
	return false
}

func endsRightAbove(sourceFile *ast.SourceFile, above, below ast.CommentRange) bool {
	gap := tsx.ECMALine(sourceFile, below.Pos()) - tsx.ECMALine(sourceFile, above.End())
	return gap == 1 || gap == 2 && strings.HasPrefix(sourceFile.Text()[below.Pos():below.End()], "/**")
}

func startsItsLine(sourceFile *ast.SourceFile, position int) bool {
	lineStart := int(sourceFile.ECMALineMap()[tsx.ECMALine(sourceFile, position)])
	return jskit.Trim(sourceFile.Text()[lineStart:position]) == ""
}
