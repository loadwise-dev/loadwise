// Port of lib/security/files/gitlab-ci.ts.
package authcryptoplaintext

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

var gitlabCiPath = jsre.MustCompile(`(?:^|\/)[^/]*\.gitlab-ci\.ya?ml$`, "i")

// Outside program jobs: Node runs these; declared because H-sec-files-ci imports them.
func IsGitlabCiFile(file string) bool {
	return gitlabCiPath.Test(system.NormalizeSlashes(file))
}

// CheckGitlabCi stays unported: it walks a YAML tree (secmisc.ParseCiDocuments and the other ci-shared helpers, which
// wait for a Go YAML parser behind the secmisc shapes), and Node runs it outside program jobs.
func CheckGitlabCi(file string, text string) []model.FileFinding {
	panic(rule.NotPorted("R-sec-auth-crypto-plaintext", "CheckGitlabCi"))
}
