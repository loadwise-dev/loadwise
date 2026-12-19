// Port of lib/security/files/circleci.ts.
package exposureprototype

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

var circleciPath = jsre.MustCompile(`(?:^|\/)\.circleci\/config\.ya?ml$`, "i")

// IsCircleciFile is isCircleciFile of circleci.ts. Outside program jobs: Node runs these; declared because
// H-sec-files-ci imports them.
func IsCircleciFile(file string) bool {
	return circleciPath.Test(system.NormalizeSlashes(file))
}

// CheckCircleci stays unported: it walks a YAML tree (secmisc.ParseCiDocuments and the other ci-shared helpers, which
// wait for a Go YAML parser behind the secmisc shapes), and Node runs it outside program jobs.
func CheckCircleci(file string, text string) []model.FileFinding {
	panic(rule.NotPorted("R-sec-exposure-prototype", "CheckCircleci"))
}
