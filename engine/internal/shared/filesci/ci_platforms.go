// Port of lib/security/files/ci-platforms.ts.
package filesci

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/exposureprototype"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// The CI/CD configuration checks beyond GitHub Actions: GitLab CI, Azure Pipelines, CircleCI and
// Bitbucket Pipelines. Each check reads only the files its platform loads by name.

// IsCiPlatformFile is isCiPlatformFile.
func IsCiPlatformFile(file string) bool {
	return authcryptoplaintext.IsGitlabCiFile(file) || exposureprototype.IsAzurePipelinesFile(file) ||
		exposureprototype.IsCircleciFile(file) || exposureprototype.IsBitbucketPipelinesFile(file)
}

// CheckCiPlatforms is checkCiPlatforms.
func CheckCiPlatforms(file string, text string) []model.FileFinding {
	findings := []model.FileFinding{}
	findings = append(findings, authcryptoplaintext.CheckGitlabCi(file, text)...)
	findings = append(findings, exposureprototype.CheckAzurePipelines(file, text)...)
	findings = append(findings, exposureprototype.CheckCircleci(file, text)...)
	findings = append(findings, exposureprototype.CheckBitbucketPipelines(file, text)...)
	return findings
}
