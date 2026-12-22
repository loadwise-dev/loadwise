package plan

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

var (
	cCommentOrLiteral = regexp.MustCompile(`//[^\n]*|/\*(?s:.*?)(?:\*/|\z)|"(?:\\.|[^"\\\n])*"|'(?:\\.|[^'\\\n])*'`)
	objectiveCSyntax  = regexp.MustCompile(`@(?:interface|protocol|class|import)\b|\bNS_ASSUME_NONNULL_BEGIN\b|(?m:^[ \t]*#[ \t]*import\b)`)
)

// isObjectiveCHeader reports a `.h` file written in Objective-C, which is not a language the scan reads. One that
// cannot be read stays listed, for the scan to report.
func isObjectiveCHeader(root, file string) bool {
	if !strings.EqualFold(jskit.NodeExtname(file), ".h") {
		return false
	}
	source, err := observed.ReadFile(filepath.Join(root, filepath.FromSlash(file)))
	// Few C headers get past the first search, so the slower clean-up of comments and strings is rare.
	return err == nil && objectiveCSyntax.Match(source) &&
		objectiveCSyntax.Match(cCommentOrLiteral.ReplaceAll(source, []byte(" ")))
}

// withoutObjectiveCHeaders leaves them out of the inventory, so they are neither counted nor parsed as C.
func withoutObjectiveCHeaders(root string, inventory []string) []string {
	return slices.DeleteFunc(slices.Clone(inventory), func(file string) bool { return isObjectiveCHeader(root, file) })
}
