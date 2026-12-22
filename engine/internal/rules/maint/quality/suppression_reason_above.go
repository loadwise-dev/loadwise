package quality

import (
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

// hasTypeReasonAbove reads the comment lines that end right above comments[index], up to the first line of code or
// blank line.
func hasTypeReasonAbove(sourceFile *ast.SourceFile, comments []ast.CommentRange, index int) bool {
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
		if !lintDirectiveComment.Test(text) && typeProblemWords.Test(text) {
			return true
		}
	}
	return false
}

func startsItsLine(sourceFile *ast.SourceFile, position int) bool {
	lineStart := int(sourceFile.ECMALineMap()[tsx.ECMALine(sourceFile, position)])
	return jskit.Trim(sourceFile.Text()[lineStart:position]) == ""
}
