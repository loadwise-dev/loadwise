package filesci

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// The hostile shapes of the TypeScript Azure, CircleCI and GitLab tests.
func TestHostileCiScriptsAreReadInLinearTime(t *testing.T) {
	const count = 80_000
	gitlab := "job:\n  script:\n    - eval " + strings.Repeat("$(echo x)`printf y` eval ", count) + strings.Repeat("$(x", count)
	longLine := "    - " + strings.Repeat("eval ", 2*count) + strings.Repeat(`"`, count) + strings.Repeat("$CI_COMMIT_MESSAGE", count/4)
	for _, test := range []struct{ file, text string }{
		{"azure-pipelines.yml", "steps:\n  - script: " + strings.Repeat("${{", 5*count) + strings.Repeat("$(Build.SourceBranch", count)},
		{".circleci/config.yml", "jobs:\n  a:\n    steps:\n      - run: " + strings.Repeat("<< pipeline.git", 2*count) + " " + strings.Repeat("eval ", 2*count)},
		{".gitlab-ci.yml", gitlab},
		{".gitlab-ci.yml", strings.Join([]string{"build:", "  script:", longLine, "    - sh -" + strings.Repeat("c", 5*count) + "x",
			"    - " + strings.Repeat("$(", 2*count), "    - " + strings.Repeat("bash -c ", count)}, "\n")},
	} {
		jsretest.FinishesSoon(t, func() { CheckCiPlatforms(test.file, test.text) })
	}
}
