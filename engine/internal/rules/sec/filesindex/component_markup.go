// Port of lib/security/files/component-markup.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// ComponentMarkupResult is the `{ findings, skipReason? }` result of checkComponentMarkup.
type ComponentMarkupResult struct {
	Findings []model.FileFinding
	// SkipReason is "" when undefined.
	SkipReason string
}

// CheckComponentMarkup is checkComponentMarkup of component-markup.ts.
func CheckComponentMarkup(file string, text string) ComponentMarkupResult {
	panic(rule.NotPorted("R-sec-files-index", "CheckComponentMarkup"))
}
