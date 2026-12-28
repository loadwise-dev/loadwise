package quality

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// The note has to speak about the directives of the whole file, not about the ones next to it.
	directiveGroupWords = jsre.MustCompile(`@?ts-(?:ignore|expect-error|nocheck)s?\b[^.;:]{0,40}\b(?:in|throughout|across)\s+(?:\W*)this\s+(?:whole\s+|entire\s+)?(?:file|module)\b`, "i")
	// A plan to remove the directives, or a rule against them, does not explain them.
	directiveTaskWords = jsre.MustCompile(`\b(?:TODO|FIXME|remov\w+|get rid|clean(?: |-)?up|replace|avoid|no longer|do not|don't|never|should)\b`, "i")
	causeWords         = jsre.MustCompile(`\b(?:because|since|due to|on purpose|intentionally|deliberately|so that|as a result)\b`, "i")
)

// fileExplainsSuppressions finds a block of comment lines that names the file's suppression directives and says why
// they are there, such as a header that explains why the file has no type declarations.
func fileExplainsSuppressions(sourceFile *ast.SourceFile, comments []ast.CommentRange) bool {
	var block strings.Builder
	explains := func() bool {
		text := block.String()
		return directiveGroupWords.Test(text) && causeWords.Test(text) && !directiveTaskWords.Test(text)
	}
	for index, comment := range comments {
		if index > 0 && tsx.ECMALine(sourceFile, comment.Pos()) > tsx.ECMALine(sourceFile, comments[index-1].End())+1 {
			if explains() {
				return true
			}
			block.Reset()
		}
		block.WriteString(sourceFile.Text()[comment.Pos():comment.End()])
		block.WriteByte('\n')
	}
	return explains()
}
