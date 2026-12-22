// Port of lib/security/files/gitlab-ci.ts.
package authcryptoplaintext

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

var (
	gitlabCiPath        = jsre.MustCompile(`(?:^|\/)[^/]*\.gitlab-ci\.ya?ml$`, "i")
	gitlabUntrustedVar  = jsre.MustCompile(`\$\{?(CI_COMMIT_(?:MESSAGE|TITLE|DESCRIPTION|AUTHOR|BRANCH|REF_NAME)|CI_MERGE_REQUEST_(?:TITLE|DESCRIPTION|SOURCE_BRANCH_NAME)|CI_EXTERNAL_PULL_REQUEST_SOURCE_BRANCH_NAME)(?!\w)`, "g")
	gitlabRemoteURL     = jsre.MustCompile(`^https?:\/\/`, "i")
	gitlabCommitInURL   = jsre.MustCompile(`\/[0-9a-f]{40}(?:\/|$)`, "i")
	gitlabGlobalKeys    = map[string]bool{"include": true, "stages": true, "variables": true, "workflow": true, "spec": true, "services": true, "cache": true}
	gitlabScriptKeys    = []string{"before_script", "script", "after_script"}
	gitlabBranchRefs    = map[string]bool{"main": true, "master": true, "head": true}
	gitlabFloatingComps = map[string]bool{"~latest": true, "main": true, "master": true, "head": true}
)

// IsGitlabCiFile is isGitlabCiFile of gitlab-ci.ts.
func IsGitlabCiFile(file string) bool {
	return gitlabCiPath.Test(system.NormalizeSlashes(file))
}

func gitlabJobLikeMaps(root *yamlkit.Map) []*yamlkit.Map {
	maps := []*yamlkit.Map{root}
	for _, pair := range root.Items {
		keyNode := secmisc.StringNode(pair.Key)
		if keyNode != nil {
			name, _ := keyNode.Value.(string)
			if name != "" && !gitlabGlobalKeys[name] {
				if m := yamlkit.AsMap(pair.Value); m != nil {
					maps = append(maps, m)
				}
			}
		}
	}
	return maps
}

func reportGitlabRemote(include *yamlkit.Map, url *yamlkit.Scalar, report secmisc.Report) {
	if url == nil || !url.HasRange {
		return
	}
	val, _ := url.Value.(string)
	if !gitlabRemoteURL.Test(val) || strings.Contains(val, "$") || gitlabCommitInURL.Test(val) {
		return
	}
	if include != nil && include.Has("integrity") {
		return
	}
	report(
		"gitlab-ci-unpinned-include",
		url.Range[0],
		fmt.Sprintf(`Remote include "%s" is fetched again on every pipeline, so whoever controls that URL can change the jobs that run with this project's secrets. Add an `+"`integrity:`"+` hash, or include a pinned project ref instead.`, val),
	)
}

func reportGitlabProject(include *yamlkit.Map, report secmisc.Report) {
	project := secmisc.StringNode(include.Get("project", true))
	if project == nil || !project.HasRange {
		return
	}
	projVal, _ := project.Value.(string)
	if strings.Contains(projVal, "$") {
		return
	}
	refNode := include.Get("ref", true)
	refScalar := secmisc.StringNode(refNode)
	hasRefStr := refScalar != nil
	refVal := ""
	if hasRefStr {
		refVal, _ = refScalar.Value.(string)
	}
	if refNode != nil && (!hasRefStr || !gitlabBranchRefs[strings.ToLower(strings.TrimSpace(refVal))]) {
		return
	}
	where := "has no `ref:`, so it follows the default branch"
	if hasRefStr {
		where = fmt.Sprintf(`follows the branch "%s"`, refVal)
	}
	report(
		"gitlab-ci-unpinned-include",
		project.Range[0],
		fmt.Sprintf(`Include from project "%s" %s, and anyone who can push there changes the jobs that run with this project's secrets. Pin `+"`ref:`"+` to a commit SHA or a protected tag.`, projVal, where),
	)
}

func reportGitlabComponent(include *yamlkit.Map, report secmisc.Report) {
	component := secmisc.StringNode(include.Get("component", true))
	if component == nil || !component.HasRange {
		return
	}
	compVal, _ := component.Value.(string)
	if strings.Contains(compVal, "$") {
		return
	}
	at := strings.LastIndex(compVal, "@")
	hasVersion := at >= 0
	version := ""
	if hasVersion {
		version = strings.TrimSpace(compVal[at+1:])
	}
	if hasVersion && !gitlabFloatingComps[strings.ToLower(version)] {
		return
	}
	where := "has no version"
	if hasVersion {
		where = fmt.Sprintf(`uses the moving version "%s"`, version)
	}
	report(
		"gitlab-ci-unpinned-include",
		component.Range[0],
		fmt.Sprintf(`CI/CD component "%s" %s, so a new release changes the jobs that run with this project's secrets. Pin a released version or a commit SHA.`, compVal, where),
	)
}

func reportGitlabIncludes(node any, report secmisc.Report) {
	var items []any
	if seq := yamlkit.AsSeq(node); seq != nil {
		items = make([]any, len(seq.Items))
		for i, item := range seq.Items {
			items[i] = item
		}
	} else {
		items = []any{node}
	}
	for _, item := range items {
		include := secmisc.MapNode(item)
		if include == nil {
			reportGitlabRemote(nil, secmisc.StringNode(item), report)
			continue
		}
		reportGitlabRemote(include, secmisc.StringNode(include.Get("remote", true)), report)
		reportGitlabProject(include, report)
		reportGitlabComponent(include, report)
	}
}

// CheckGitlabCi is checkGitlabCi of gitlab-ci.ts.
func CheckGitlabCi(file string, text string) []model.FileFinding {
	if !IsGitlabCiFile(file) {
		return nil
	}
	parsed := secmisc.ParseCiDocuments(text)
	if parsed == nil {
		return nil
	}
	// Read once: every job asks for offsets into the same text.
	source := secmisc.NewUnitText(text)
	for _, root := range parsed.Roots {
		reportGitlabIncludes(root.Get("include", true), parsed.Report)
		for _, job := range gitlabJobLikeMaps(root) {
			var scripts []*yamlkit.Scalar
			for _, key := range gitlabScriptKeys {
				scripts = append(scripts, secmisc.ScriptStrings(job.Get(key, true))...)
			}
			secmisc.ReportShellInjectionsIn(scripts, source, gitlabUntrustedVar, "gitlab-ci-script-injection", parsed.Report)
			secmisc.ReportMutableImage(job.Get("image", true), "gitlab-ci-unpinned-image", "Job", parsed.Report)
		}
	}
	return secmisc.SortFindings(*parsed.Findings)
}
