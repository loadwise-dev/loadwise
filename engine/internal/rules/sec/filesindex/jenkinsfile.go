// Port of lib/security/files/jenkinsfile.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// IsJenkinsfile is isJenkinsfile of jenkinsfile.ts.
func IsJenkinsfile(file string) bool {
	panic(rule.NotPorted("R-sec-files-index", "IsJenkinsfile"))
}

// CheckJenkinsfile is checkJenkinsfile of jenkinsfile.ts.
func CheckJenkinsfile(text string) []model.FileFinding {
	panic(rule.NotPorted("R-sec-files-index", "CheckJenkinsfile"))
}
