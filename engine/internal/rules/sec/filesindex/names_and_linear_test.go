package filesindex

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
)

// Cases of the TypeScript file check tests.

func TestInfrastructureFilesAreRecognisedByName(t *testing.T) {
	for _, test := range []struct {
		name      string
		recognise func(string) bool
		yes, no   []string
	}{
		{"Dockerfile", IsDockerfile,
			[]string{"Dockerfile", "prod.Dockerfile", "Dockerfile.dev", "api/Dockerfile", "Dockerfile.prod"},
			[]string{"README.md", "Dockerfile.md", "dockerfile.test.ts", "Dockerfile.dockerignore"}},
		{"hosting", IsHostingConfigFile,
			[]string{"vercel.json", "apps/web/vercel.json", "netlify.toml", "public/_headers", `dist\_redirects`},
			[]string{"vercel.json.bak", "my-vercel.json", "netlify.yml", "headers", "_headers.txt"}},
		{"Jenkinsfile", IsJenkinsfile,
			[]string{"Jenkinsfile", "ci/Jenkinsfile.release", "deploy.jenkinsfile", `jobs\nightly.Jenkinsfile`},
			[]string{"Jenkinsfile-notes.md", "jenkins.groovy", "README.jenkinsfile.md"}},
	} {
		for _, file := range test.yes {
			if !test.recognise(file) {
				t.Errorf("%s: %s is not recognised", test.name, file)
			}
		}
		for _, file := range test.no {
			if test.recognise(file) {
				t.Errorf("%s: %s is recognised", test.name, file)
			}
		}
	}
}

func TestHostileHostingFilesAreReadInLinearTime(t *testing.T) {
	const size = 800_000
	for file, text := range map[string]string{
		"vercel.json":  strings.Repeat("[", size),
		"netlify.toml": "[[headers]]\n[headers.values]\nA = \"\"\"" + strings.Repeat(" x", size),
		"_redirects":   "/a https://" + strings.Repeat(":a", size),
		"_headers":     "/a\n" + strings.Repeat("  A: ", size),
	} {
		jsretest.FinishesSoon(t, func() { CheckHostingConfig(file, text) })
	}
}

func TestHostileJenkinsfilesAreReadInLinearTime(t *testing.T) {
	bindings := strings.Repeat("A = credentials('x')\n", 16_000)
	for _, text := range []string{
		strings.Repeat(`sh "${`, 400_000),
		strings.Repeat("withCredentials([", 200_000),
		strings.Repeat("environment {", 200_000),
		strings.Repeat("booleanParam(name: 'X'", 200_000),
		strings.Repeat("/*", 400_000),
		`sh "` + strings.Repeat("$a.", 270_000),
		`sh "` + strings.Repeat("$TAG_NAME ", 80_000) + `"`,
		`sh "${` + strings.Repeat("a ? (b : ", 100_000) + strings.Repeat("c ? d : e", 100_000) + `}"`,
		"environment {\n" + bindings + "}\n" + strings.Repeat("sh \"x\"\n", 16_000) + `sh "echo ${A0}"`,
	} {
		jsretest.FinishesSoon(t, func() { CheckJenkinsfile(text) })
	}
}

func TestHostileWorkflowExpressionsAreReadInLinearTime(t *testing.T) {
	const count = 80_000
	runStep := func(lines ...string) string {
		return "on: issues\njobs:\n  triage:\n    runs-on: ubuntu-latest\n    steps:\n" + strings.Join(lines, "\n")
	}
	checks := strings.TrimSuffix(strings.Repeat("contains(github.event.issue.title, 'x') && ", count), " && ")
	for _, test := range []struct {
		name, text string
		findings   int
	}{
		{"unterminated expressions", runStep("      - run: |", strings.Repeat("          echo ${{ github.sha } }\n", count)), 0},
		{"boolean uses of event text", runStep("      - run: echo ${{ " + checks + " }}"), 0},
		{"unclosed index brackets", runStep("      - run: echo ${{ " + strings.Repeat("github.event.pages[", count) +
			" github.event.pages[0].page_name }}"), 1},
		{"unterminated strings", runStep("      - run: |", strings.Repeat("          echo ${{ 'x\n", count)), 0},
		{"repeated quotes", runStep(`      - run: echo "${{{` + strings.Repeat("''", count) + `"`), 0},
	} {
		jsretest.FinishesSoon(t, func() {
			if findings := CheckGithubActions(".github/workflows/a.yml", test.text, nil); len(findings) != test.findings {
				t.Errorf("%s: %d findings, want %d", test.name, len(findings), test.findings)
			}
		})
	}
}
