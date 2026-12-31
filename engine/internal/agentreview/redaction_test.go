package agentreview

import (
	"slices"
	"strings"
	"testing"
)

// Synthetic values, split so the test source itself holds no credential-shaped literal.
const (
	fakePassword  = "hunter2" + "hunter2"
	fakeBase64Key = "q8Zr3VbN1x" + "Lk7Pw2Ys9Dm4Hf6Tg0Jc5Ue8Ra1Wn3Qo7Xi2Kb9Ml4Vd6Ep0"
)

func redacts(line string) bool { return redactExcerpt([]string{line}, 1, nil)[0] == redactedLine }

func TestRedactedLines(t *testing.T) {
	hidden := []string{
		"POSTGRES_PASSWORD: " + fakePassword,
		"  - POSTGRES_PASSWORD=" + fakePassword,
		"spring.datasource.password=" + fakePassword,
		"export API_KEY=abcdef123456",
		`  "signingKey": "` + fakeBase64Key + `",`,
		`  "material": "` + fakeBase64Key + `",`,
	}
	for _, name := range []string{"DB_PASS", "pass", "signingKey", "hmacKey", "encryptionKey", "masterKey", "passphrase"} {
		hidden = append(hidden, name+`: "`+fakePassword+`"`)
	}
	for _, quote := range []string{`"`, "'", "`"} {
		hidden = append(hidden, "const passphrase = "+quote+"my "+fakePassword+quote+";", `"password": `+quote+"  two words  "+quote)
	}
	for _, connection := range []string{
		"postgres://sample:" + fakePassword + "@db.example.test/demo",
		"redis://:" + fakePassword + "@cache.example.test/0",
		"Server=db.example.test;User ID=sample;Pwd=" + fakePassword + ";",
		"host=db.example.test password='two words' dbname=demo",
	} {
		hidden = append(hidden, `const connection = "`+connection+`";`)
	}
	// Every provider token marker, on a line that names nothing.
	for _, marker := range []string{"phx_", "phs_", "pypi-AgEIcHlwaS5vcmc", "AKIA", "ASIA", "ghp_", "github_pat_", "xoxb-",
		"sk_live_", "rk_live_", "AIza", "SG.", "glpat-", "whsec_", "npm_", "sk-proj-", "sk-", "SK", "sk-ant-"} {
		hidden = append(hidden, "value("+marker+"0000)")
	}
	for _, line := range hidden {
		if !redacts(line) {
			t.Errorf("visible: %s", line)
		}
	}
	for _, line := range []string{
		"const token = jwt.sign(payload, secret);",
		"  password: string;",
		"const apiKey = process.env.API_KEY;",
		"export API_KEY=$API_KEY",
		"router.post('/api/v1/organizations/members/invitations/accept', handler);",
		`const passport = require("passport");`,
		`const endpoint = "https://service.example.test:8443/status";`,
	} {
		if redacts(line) {
			t.Errorf("hidden: %s", line)
		}
	}
}

func TestKeyBlocksAndFlaggedLines(t *testing.T) {
	block := []string{"-----BEGIN ENCRYPTED PRIVATE KEY-----", "Zm9v", "YmFy", "-----END ENCRYPTED PRIVATE KEY-----"}
	hidden := func(count int) []string { return slices.Repeat([]string{redactedLine}, count) }
	for _, test := range []struct {
		lines, want []string
		start       int
		flagged     map[int]bool
	}{
		{lines: slices.Concat([]string{"a"}, block, []string{"b"}), want: slices.Concat([]string{"a"}, hidden(4), []string{"b"})},
		{lines: []string{"a", block[0], block[1]}, want: []string{"a", redactedLine, redactedLine}},
		{lines: []string{"Zm9vYmFy", "YmF6cXV4==", "-----END RSA PRIVATE KEY-----", "c"}, want: append(hidden(3), "c")},
		{lines: []string{"a", "const value = lookup;", "b"}, want: []string{"a", redactedLine, "b"}, start: 10, flagged: map[int]bool{11: true}},
	} {
		if got := redactExcerpt(test.lines, max(test.start, 1), test.flagged); !slices.Equal(got, test.want) {
			t.Errorf("%s: %q", strings.Join(test.lines, "|"), got)
		}
	}
}

func TestSensitiveFiles(t *testing.T) {
	for _, file := range []string{`C:\app\.env`, `app\.npmrc`, "app/credentials.json", "/x/id_rsa", "infra/prod.TFVARS"} {
		if withheldExcerptReason("large-module", file) == "" {
			t.Errorf("not withheld: %s", file)
		}
	}
	if reason := withheldExcerptReason("large-module", `app\.env\config.ts`); reason != "" {
		t.Errorf("withheld: %s", reason)
	}
	if withheldExcerptReason("hardcoded-secret", "src/a.ts") == "" {
		t.Error("a credential rule keeps its excerpt")
	}
}
