// Port of lib/security/files/github-actions.ts.
package filesindex

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// IsGithubActionsFile is isGithubActionsFile of github-actions.ts.
func IsGithubActionsFile(file string) bool {
	panic(rule.NotPorted("R-sec-files-index", "IsGithubActionsFile"))
}

// CheckGithubActions is checkGithubActions of github-actions.ts. repository is nil when undefined, which defaults to
// the unknown repository.
func CheckGithubActions(file string, text string, repository *model.WorkflowRepository) []model.FileFinding {
	panic(rule.NotPorted("R-sec-files-index", "CheckGithubActions"))
}
