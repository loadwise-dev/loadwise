package reportfp

import (
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

// Every value here is invented. `zq` marks what must never reach the public issue URL.
var privateText = [][2]string{
	{"Windows path with spaces", `loadwise check C:\Users\Zqann Zqlee\zqacme\src --only perf`},
	{"Windows path with forward slashes", "loadwise check C:/Users/zqann/zqacme"},
	{"home folder ending in a name with a space", `loadwise check C:\Users\Zqann Zqlee`},
	{"UNC path", `loadwise check \\zqserver\zqshare\Zq Folder\app`},
	{"UNC path with forward slashes", "loadwise check //zqserver/zqshare/app"},
	{"file URL", "see file:///C:/Users/Zqann Zqlee/zqacme/a.ts"},
	{"parent path", "check -p ../zqacme/api"},
	{"parent path with backslashes", `check -p ..\zqacme-secret\api`},
	{"Linux home with spaces", "check /home/zqann/Zq Project/x"},
	{"macOS home", "check /Users/zqann/zqacme"},
	{"tilde path", "check ~/zqclients/zqacme"},
	{"environment variable path", `check %USERPROFILE%\zqacme and $HOME/zqacme`},
	{"relative folder", `check apps/zqacme-billing and zqacme\api`},
	{"scoped package", "check --workspace @zqacme/billing"},
	{"single-quoted relative path", `open 'zqacme\Zq Folder\file'`},
	{"stack frame", `at run (C:\Users\zqann\zqacme\src\a.ts:12:3)`},
	{"name with an apostrophe", `check C:\Users\Zq'Brien\zqacme`},
	{"token flag", "check --token zqsecretvalue"},
	{"token flag with =", "check --token=zqsecretvalue"},
	{"password flag", `check --password "zq secret value"`},
	{"api key flag", "check --api-key zqsecretvalue --only perf"},
	{"api key flag with =", "check --api-key='zqsecretvalue'"},
	{"environment assignment", "DB_PASSWORD=zqsecretvalue npm test"},
	{"assignment with spaces", "password = zqsecretvalue"},
	{"assigned path with spaces", `AUTH_DIR=C:\Users\Zqann Zqlee\keys`},
	{"name and colon", "the config has password: zqsecretvalue"},
	{"bearer header", `-H "Authorization: Bearer zqsecretvalue"`},
	{"basic header", "Authorization: Basic enFzZWNyZXQ6enE="},
	{"bare header value", "authorization=zqsecretvalue"},
	{"cookie header", `-H "Cookie: session=zqsecretvalue; other=zqother"`},
	{"key header", "X-Api-Key: zqsecretvalue"},
	{"URL credentials", "clone https://zqann:zqsecretvalue@git.example.com/zqacme/repo.git"},
	{"URL query token", "get https://example.com/x?access_token=zqsecretvalue"},
	{"credentials without a scheme", "redis zqann:zqsecretvalue@cache.example.com"},
	{"git remote", "clone git@git.example.com:zqacme/repo.git"},
	{"email", "ask zqann.lee@example.co.uk"},
	{"user at host", "ssh zqann@zqbuildbox"},
	{"unnamed long token", "it printed zq4f9a8b7c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f"},
	{"quoted POSIX path", `"/Users/Zqann Zqlee/Bearer Project/file.ts"`},
	{"root level file", `"/Zq Project.txt"`},
	{"escaped quote", `"/Users/Zqann Zqlee/zq\"backup file.ts"`},
	{"trailing separator", `Use "C:\Zq Project\" and keep "this".`},
	{"URL inside a quoted path", `"/Users/Zqann Zqlee/https://zqu:zqp@host/file"`},
}

func TestNoPrivateTextReachesTheURL(t *testing.T) {
	leak := regexp.MustCompile(`(?i)zq|enFz`)
	for _, private := range privateText {
		text := private[1]
		address, err := IssueURL(Issue{Rule: "array-repeated-find", Command: &text, Expected: &text, Note: &text}, Environment{})
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		for name, values := range parsed.Query() {
			if name != "version" && leak.MatchString(values[0]) {
				t.Errorf("%s: %s leaks %q", private[0], name, values[0])
			}
		}
	}
}

func TestSanitize(t *testing.T) {
	// "" stands for a text that stays as it is.
	for text, want := range map[string]string{
		"npx loadwise@latest check --only perf --json":                                "",
		"loadwise 0.13.0 on Node v26.15.0 reports array-repeated-find twice":          "",
		"The read/write path and input/output are fine, and/or N/A here.":             "",
		"The lookup runs on 3 fixed items on 12/30/2026, so the key is constant.":     "",
		"See https://loadwise.mintlify.app/rules/array-repeated-find for details":     "",
		"loadwise explain no-await-in-loop":                                           "",
		"The token is validated before the password check runs.":                      "",
		`check C:\zqa\zqb.ts --only perf`:                                             "check <redacted-path> --only perf",
		"see /srv/zqa/b.ts:12:3 then retry":                                           "see <redacted-path> then retry",
		"check --token zqv --only perf":                                               "check --token <redacted-token> --only perf",
		`Run "/tmp/a b/file" and then "/x/y"`:                                         `Run "<redacted-path>" and then "<redacted-path>"`,
		"  many \u00a0 \n spaces  ":                                                   "many spaces",
		"postgres://user:pass@db.internal/prod Bearer secret123 ghp_1234567890abcdef": "<redacted-url> Bearer <redacted-token> <redacted-token>",
	} {
		if want == "" {
			want = text
		}
		if got := Sanitize(text); got != want {
			t.Errorf("Sanitize(%q) = %q, want %q", text, got, want)
		}
	}
}

func TestSanitizingLongRepetitiveInputEnds(t *testing.T) {
	for _, unit := range []string{"a ", "a.", "a:", "a/", `C:\a `, "--token", "key", "%a", `\`} {
		started := time.Now()
		Sanitize(strings.Repeat(unit, 20_000))
		if elapsed := time.Since(started); elapsed > 10*time.Second {
			t.Errorf("%q took %s", unit, elapsed)
		}
	}
}

func TestRun(t *testing.T) {
	environment := Environment{Version: "1.2.3", NodeVersion: "v26.0.0", Platform: "linux"}
	result, err := Run([]string{"--rule", "array-repeated-find", "--note", "Lookup runs on 3 fixed items * ~"}, environment)
	if err != nil || result.Open != "" || !strings.HasSuffix(result.Stdout, "Re-run with --open to launch this URL in your browser.\n") ||
		!strings.Contains(result.Stdout, "https://github.com/loadwise-dev/loadwise/issues/new?template=false-positive.yml&title=%5BFP%5D+array-repeated-find%3A+Lookup+runs+on+3+fixed+items+*+%7E&") ||
		!strings.Contains(result.Stdout, "&version=1.2.3+%28Node+v26.0.0%2C+linux%29") {
		t.Errorf("%v %s", err, result.Stdout)
	}
	result, err = Run([]string{"--rule", "array-repeated-find", "--open"}, environment)
	if err != nil || !strings.HasPrefix(result.Open, issuesURL+"?") || !strings.Contains(result.Stdout, "Opening in your default browser.") {
		t.Errorf("--open: %v %+v", err, result)
	}
	if help, err := Run([]string{"-h"}, environment); err != nil || !strings.HasPrefix(help.Stdout, "Usage: loadwise report-fp --rule") {
		t.Errorf("-h: %v %q", err, help.Stdout)
	}
	for _, check := range []struct{ rule, want string }{{"not-a-real-rule-id", "Unknown rule"}, {"", "Usage:"}} {
		if _, err := Run([]string{"--rule", check.rule}, environment); err == nil || !strings.HasPrefix(err.Error(), check.want) {
			t.Errorf("rule %q: %v", check.rule, err)
		}
	}
}
