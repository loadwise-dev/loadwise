package exposureprototype

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func placesOf(findings []model.FileFinding) []string {
	places := []string{}
	for _, finding := range findings {
		places = append(places, fmt.Sprintf("%s %d:%d", finding.RuleID(), finding.Line(), finding.Column()))
	}
	return places
}

// The expected places are the output of the TypeScript checks for the same text.
func TestCiFilesAreReadAsJavaScriptReadsThem(t *testing.T) {
	for _, testCase := range []struct {
		name  string
		file  string
		check func(file string, text string) []model.FileFinding
		text  string
		want  []string
	}{
		{
			"an orb version ends at a second @", ".circleci/config.yml", CheckCircleci,
			"orbs:\n  a: x/y@dev:one@two\n  b: x/y@volatile@1\n  c: x/y@1.0@volatile\n",
			[]string{"circleci-unpinned-orb 2:6", "circleci-unpinned-orb 3:6"},
		},
		{
			"trim removes U+FEFF and keeps U+0085, and İ lowercases to two characters", ".circleci/config.yml", CheckCircleci,
			"orbs:\n  a: \"\\uFEFFx/y@volatile\\uFEFF\"\n  b: \"x/y@volatile\\u0085\"\n  c: \"CIRCLECİ/y@volatile\"\n",
			[]string{"circleci-unpinned-orb 2:6", "circleci-unpinned-orb 4:6"},
		},
		{
			"columns count UTF-16 units", ".circleci/config.yml", CheckCircleci,
			"jobs:\n  é😀:\n    steps:\n      - run: echo 😀 << pipeline.git.branch >>\n      - run: |\n          echo é😀\n          echo 😀; eval \"é $CIRCLE_BRANCH\"\n",
			[]string{"circleci-script-injection 4:22", "circleci-script-injection 7:28"},
		},
		{
			"an Azure task name is trimmed as JavaScript trims it", "azure-pipelines.yml", CheckAzurePipelines,
			"steps:\n- task: \"\\uFEFFBash@3\"\n  inputs:\n    script: echo é😀 $(Build.SourceBranchName)\n- task: \"Bash\\u0085@3\"\n  inputs:\n    script: echo $(Build.SourceBranchName)\n",
			[]string{"azure-pipelines-script-injection 4:22"},
		},
		{
			"an image name is trimmed as JavaScript trims it", "bitbucket-pipelines.yml", CheckBitbucketPipelines,
			"image: \"node:latest\\uFEFF\"\npipelines:\n  default:\n    - step:\n        image: \"node:latest\\u0085\"\n        script:\n          - echo é😀; eval \"$BITBUCKET_BRANCH\"\n",
			[]string{"bitbucket-pipelines-unpinned-image 1:8", "bitbucket-pipelines-script-injection 7:29"},
		},
	} {
		if got := placesOf(testCase.check(testCase.file, testCase.text)); !slices.Equal(got, testCase.want) {
			t.Errorf("%s:\n  want %q\n  got  %q", testCase.name, testCase.want, got)
		}
	}
}

// A line of many commands took time quadratic in its length: more than a minute for this one.
func TestLongCircleCommandIsReadOnce(t *testing.T) {
	text := "jobs:\n  a:\n    steps:\n      - run: " + strings.Repeat("eval x;", 60_000) + "eval $CIRCLE_BRANCH\n"
	start := time.Now()
	findings := CheckCircleci(".circleci/config.yml", text)
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the command took %v", elapsed)
	}
	if len(findings) != 1 {
		t.Errorf("%d findings, want 1", len(findings))
	}
}
