package polyglot

import (
	"strings"
	"testing"
)

// The stream may carry blank lines and warnings between matches; a damaged match is never dropped silently.
func TestReadMatchesKeepsOnlyMatchesAndReportsDamagedOnes(t *testing.T) {
	const good = `{"file":"app.py","ruleId":"example","message":"example","text":"f()",` +
		`"range":{"start":{"line":0,"column":0},"byteOffset":{"start":0,"end":3}}}`
	read := func(output string) (int, string) {
		count := 0
		err := readMatches(strings.NewReader(output), func(*match) error {
			count++
			return nil
		})
		if err != nil {
			return count, err.Error()
		}
		return count, ""
	}
	if count, failure := read("\n  \nwarning: unsupported option\n" + good + "\n  \n"); count != 1 || failure != "" {
		t.Errorf("%d %q", count, failure)
	}
	if _, failure := read(`{"file":`); failure != "ast-grep returned malformed match JSON." {
		t.Errorf("%q", failure)
	}
	for _, damaged := range []string{
		`{}`,
		strings.Replace(good, `"file":"app.py"`, `"file":""`, 1),
		strings.Replace(good, `"ruleId":"example"`, `"ruleId":""`, 1),
		strings.Replace(good, `"start":{"line":0,"column":0}`, `"start":{"column":1}`, 1),
		strings.Replace(good, `"start":{"line":0,"column":0}`, `"start":{"line":0,"column":null}`, 1),
		strings.Replace(good, `"start":{"line":0,"column":0}`, `"start":{"line":-1,"column":0}`, 1),
		strings.Replace(good, `"start":{"line":0,"column":0}`, `"start":{"line":0,"column":0.5}`, 1),
	} {
		if _, failure := read(damaged); failure != "ast-grep returned an incomplete match." {
			t.Errorf("%s: %q", damaged, failure)
		}
	}
}
