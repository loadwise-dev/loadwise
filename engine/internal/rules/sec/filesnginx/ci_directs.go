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
		rule.Direct{
			Entry: "checkWebServerConfig", Checker: "sec", Unit: "R-sec-files-nginx",
			Run: replayWebServerConfig,
		},
		rule.Direct{Entry: "checkTemplateUrlBindings", Checker: "sec", Unit: "R-sec-files-nginx", Run: replayTemplateURLBindings},
	)
}

func replayWebServerConfig(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := recordedTargetText(call)
	if err != nil {
		return nil, err
	}
	return CheckWebServerConfig(text), nil
}

func replayTemplateURLBindings(call *rule.DirectCall) ([]*rule.Finding, error) {
	text, err := recordedTargetText(call)
	if err != nil {
		return nil, err
	}
	return CheckTemplateUrlBindings(call.Scan.FS, call.Target, text, nil), nil
}

func recordedTargetText(call *rule.DirectCall) (string, error) {
	text, found := call.Files[call.Target]
	if !found {
		return "", rule.Unsupported("the golden of %s records no text for its target %q", call.Entry, call.Target)
	}
	return text, nil
}
