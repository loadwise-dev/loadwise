package filesindex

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
		reason := ""
		if finding.String("contextualReason") != "" {
			reason = " contextual"
		}
		places = append(places, fmt.Sprintf("%s %d:%d%s", finding.RuleID(), finding.Line(), finding.Column(), reason))
	}
	return places
}

func checkDockerfileText(text string) []model.FileFinding {
	lockfileBeside := true
	return CheckDockerfile(nil, "Dockerfile", text, &lockfileBeside)
}

func checkEnvTemplate(text string) []model.FileFinding {
	return CheckSecrets(".env.example", text, nil)
}

// The expected places are the output of the TypeScript checks for the same text.
func TestFileChecksOfContinuedLinesAndParagraphs(t *testing.T) {
	const strong = "=" + sampleStrongValue + "\n"
	for _, testCase := range []struct {
		name  string
		check func(text string) []model.FileFinding
		text  string
		want  []string
	}{
		{
			"continuations, a heredoc and two stages of one alias", checkDockerfileText,
			"FROM node:20 AS Base\nFROM other AS base\nCOPY package-lock.json .\nRUN echo é \\\n  && npm \\\n  install\nFROM BASE\nRUN <<EOF\nsh -c \"npm install\" \\\n && echo \"a;b\"\nEOF\n",
			[]string{"dockerfile-runs-as-root 7:1", "dockerfile-unpinned-base-image 2:1", "dockerfile-npm-install 4:1", "dockerfile-npm-install 9:1"},
		},
		{
			"a dynamic base that selects non-root stages", checkDockerfileText,
			"FROM node:20 AS app-dev\nUSER node\nFROM node:20 AS app-prod\nUSER node\nFROM node:20 AS root.x\nARG KIND\nFROM APP-$KIND\n",
			[]string{},
		},
		{
			"a sample comment holds until the paragraph ends", checkEnvTemplate,
			"# example only\nOTHER=1\n#note\nA_TOKEN" + strong + "\u00a0\nB_TOKEN" + strong + "# dummy\nC_TOKEN" + strong + "\nD_TOKEN" + strong,
			[]string{"committed-secret 4:1 contextual", "committed-secret 6:1", "committed-secret 8:1 contextual", "committed-secret 10:1"},
		},
		{
			"token columns count UTF-16 units", checkEnvTemplate,
			"é😀 ghp_Zq8vK2mN7pR4tW9xY3bC6dF1gH5jL0sA1b2C 😀 ghp_Zq8vK2mN7pR4tW9xY3bC6dF1gH5jL0sA1b2D",
			[]string{"committed-secret 1:5", "committed-secret 1:49"},
		},
	} {
		if got := placesOf(testCase.check(testCase.text)); !slices.Equal(got, testCase.want) {
			t.Errorf("%s:\n  want %q\n  got  %q", testCase.name, testCase.want, got)
		}
	}
}

// Files that took from 25 seconds to minutes when each line, stage or document read the text before it again.
func TestLargeFilesAreReadOnce(t *testing.T) {
	const pod = "apiVersion: v1\nkind: Pod\nx: '{{ '\n"
	checkKubernetesText := func(text string) []model.FileFinding { return CheckKubernetes(text).Findings }
	for _, testCase := range []struct {
		name  string
		check func(text string) []model.FileFinding
		text  string
	}{
		{"a long RUN", checkDockerfileText, "FROM a:1\nCOPY package-lock.json .\nRUN " + strings.Repeat("abcd ", 100_000)},
		{"a RUN of many lines", checkDockerfileText, "FROM a:1\nRUN a\\\n" + strings.Repeat("ab\\\n", 400_000)},
		{"a heredoc of many continued lines", checkDockerfileText, "FROM a:1\nCOPY package-lock.json .\nRUN <<EOF\n" + strings.Repeat("ab\\\n", 125_000) + "\nEOF\n"},
		{"a paragraph of many entries", checkEnvTemplate, strings.Repeat("A_TOKEN=x\n", 80_000)},
		{"many Helm maps", checkKubernetesText, pod + "l:\n" + strings.Repeat("- a: b\n", 140_000)},
		{"many invalid documents", checkKubernetesText, pod + strings.Repeat("---\n]\n", 80_000)},
	} {
		start := time.Now()
		testCase.check(testCase.text)
		if elapsed := time.Since(start); elapsed > 8*time.Second {
			t.Errorf("%s took %v", testCase.name, elapsed)
		}
	}
}
