package filesreview

import "testing"

// Cases of the TypeScript files-scope tests; want "" stands for no reason.
func TestReviewDirectivesByCommentSyntax(t *testing.T) {
	directive := func(ruleID string) string { return "  // loadwise-reviewed " + ruleID + " -- validated upstream" }
	for _, test := range []struct {
		file, text string
		line       int
		ruleID     string
		want       string
	}{
		{"Dockerfile", "# loadwise-reviewed dockerfile-runs-as-root -- builder image only\nFROM node:22", 2, "dockerfile-runs-as-root", "Reviewed in source: builder image only"},
		{"Dockerfile", "# loadwise-reviewed dockerfile-runs-as-root -- builder image only\nFROM node:22", 2, "committed-secret", ""},
		{".env", "JWT_SECRET=abc # loadwise-reviewed committed-secret -- rotated, test tenant", 1, "committed-secret", "Reviewed in source: rotated, test tenant"},
		{".env", `VALUE="text # loadwise-reviewed committed-secret -- quoted"`, 1, "committed-secret", ""},
		{"Dockerfile", "FROM node:22 # loadwise-reviewed dockerfile-runs-as-root\nx", 2, "x", ""},
		{"ci/Jenkinsfile", "pipeline {\n" + directive("jenkinsfile-script-injection") + "\n  sh \"echo ${env.BRANCH_NAME}\"\n}", 3, "jenkinsfile-script-injection", "Reviewed in source: validated upstream"},
		{"infra/main.tf", "resource \"aws_db_instance\" \"a\" {\n" + directive("terraform-hardcoded-credential") + "\n  password = \"x\"\n}", 3, "terraform-hardcoded-credential", "Reviewed in source: validated upstream"},
		{"infra/main.tf", "target = 1 // owner's note // loadwise-reviewed sample -- intentional", 1, "sample", "Reviewed in source: intentional"},
		{"infra/main.tf", `target = "// loadwise-reviewed sample -- literal"`, 1, "sample", ""},
		{"Dockerfile", "FROM node:22\n" + directive("dockerfile-runs-as-root") + "\nUSER root", 3, "dockerfile-runs-as-root", ""},
	} {
		got := ""
		if lookup := FileReviewReason(test.file, test.text); lookup != nil {
			if reason := lookup(test.line, test.ruleID); reason != nil {
				got = *reason
			}
		}
		if got != test.want {
			t.Errorf("%s line %d %s: %q, want %q", test.file, test.line, test.ruleID, got, test.want)
		}
	}
}
