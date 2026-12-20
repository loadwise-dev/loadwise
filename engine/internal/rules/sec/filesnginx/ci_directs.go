package filesnginx

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/authcryptoplaintext"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/exposureprototype"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/filesindex"
)

func init() {
	rule.RegisterDirect(
		rule.Direct{
			Entry: "checkGitlabCi", Checker: "sec", Unit: "R-sec-auth-crypto-plaintext",
			Rules: []string{"gitlab-ci-unpinned-include", "gitlab-ci-script-injection", "gitlab-ci-unpinned-image"},
			Run:   filesindex.FileCheckReplay(authcryptoplaintext.CheckGitlabCi),
		},
		rule.Direct{
			Entry: "checkAzurePipelines", Checker: "sec", Unit: "R-sec-exposure-prototype",
			Rules: []string{"azure-pipelines-script-injection"},
			Run:   filesindex.FileCheckReplay(exposureprototype.CheckAzurePipelines),
		},
		rule.Direct{
			Entry: "checkCircleci", Checker: "sec", Unit: "R-sec-exposure-prototype",
			Rules: []string{"circleci-script-injection", "circleci-unpinned-orb", "circleci-unpinned-image"},
			Run:   filesindex.FileCheckReplay(exposureprototype.CheckCircleci),
		},
		rule.Direct{
			Entry: "checkBitbucketPipelines", Checker: "sec", Unit: "R-sec-exposure-prototype",
			Rules: []string{"bitbucket-pipelines-unpinned-image", "bitbucket-pipelines-script-injection"},
			Run:   filesindex.FileCheckReplay(exposureprototype.CheckBitbucketPipelines),
		},
		rule.Direct{
			Entry: "checkPackageScripts", Checker: "sec", Unit: "R-sec-files-nginx",
			Rules: []string{remoteCodeRule, tlsRule},
			Run:   filesindex.FileCheckReplay(CheckPackageScripts),
		},
	)
}
