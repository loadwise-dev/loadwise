// Port of lib/security/files/bitbucket-pipelines.ts.
package exposureprototype

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

var (
	bitbucketPipelinesPath = jsre.MustCompile(`(?:^|\/)bitbucket-pipelines\.ya?ml$`, "i")
	bitbucketUntrustedVar  = jsre.MustCompile(`\$\{?(BITBUCKET_BRANCH)(?!\w)`, "g")
	bitbucketScriptKeys    = []string{"script", "after-script"}
)

// IsBitbucketPipelinesFile is isBitbucketPipelinesFile of bitbucket-pipelines.ts.
func IsBitbucketPipelinesFile(file string) bool {
	return bitbucketPipelinesPath.Test(system.NormalizeSlashes(file))
}

// CheckBitbucketPipelines is checkBitbucketPipelines of bitbucket-pipelines.ts.
func CheckBitbucketPipelines(file string, text string) []model.FileFinding {
	if !IsBitbucketPipelinesFile(file) {
		return nil
	}
	parsed := secmisc.ParseCiDocuments(text)
	if parsed == nil {
		return nil
	}
	source := secmisc.NewUnitText(text)
	for _, root := range parsed.Roots {
		secmisc.ReportMutableImage(root.Get("image", true), "bitbucket-pipelines-unpinned-image", "Build", parsed.Report)
		for _, item := range secmisc.ListItemMaps(root) {
			step := secmisc.MapNode(item.Get("step", true))
			if step == nil {
				continue
			}
			var scripts []*yamlkit.Scalar
			for _, key := range bitbucketScriptKeys {
				scripts = append(scripts, secmisc.ScriptStrings(step.Get(key, true))...)
			}
			secmisc.ReportShellInjectionsIn(scripts, source, bitbucketUntrustedVar, "bitbucket-pipelines-script-injection", parsed.Report)
			secmisc.ReportMutableImage(step.Get("image", true), "bitbucket-pipelines-unpinned-image", "Step", parsed.Report)
		}
	}
	return secmisc.SortFindings(*parsed.Findings)
}
