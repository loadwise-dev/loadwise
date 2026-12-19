// Port of lib/security/files/bitbucket-pipelines.ts.
package exposureprototype

import (
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

var bitbucketPipelinesPath = jsre.MustCompile(`(?:^|\/)bitbucket-pipelines\.ya?ml$`, "i")

// IsBitbucketPipelinesFile is isBitbucketPipelinesFile of bitbucket-pipelines.ts. Outside program jobs: Node runs
// these; declared because H-sec-files-ci imports them.
func IsBitbucketPipelinesFile(file string) bool {
	return bitbucketPipelinesPath.Test(system.NormalizeSlashes(file))
}

// CheckBitbucketPipelines stays unported: it walks a YAML tree (secmisc.ParseCiDocuments and the other ci-shared
// helpers, which wait for a Go YAML parser behind the secmisc shapes), and Node runs it outside program jobs.
func CheckBitbucketPipelines(file string, text string) []model.FileFinding {
	panic(rule.NotPorted("R-sec-exposure-prototype", "CheckBitbucketPipelines"))
}
