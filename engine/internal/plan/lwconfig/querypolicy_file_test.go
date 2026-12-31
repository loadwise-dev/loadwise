package lwconfig

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// Writes a --policy file and loads it, returning the validated policy as JSON.
func loadPolicyText(t *testing.T, name, content string) (string, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	policy, err := LoadQueryPolicy(path)
	if err != nil {
		return "", err
	}
	return jskit.JSONStringify(policy), nil
}

func TestFireAndForgetIsANonemptyListOfNames(t *testing.T) {
	const accepted = `{"fireAndForget":["trackEvent"]}`
	if got, err := loadPolicyText(t, "policy.json", accepted); err != nil || got != accepted {
		t.Errorf("got %s, %v", got, err)
	}
	for _, names := range []string{`[]`, `["not a name"]`, `"trackEvent"`} {
		_, err := loadPolicyText(t, "policy.json", `{"fireAndForget":`+names+`}`)
		if err == nil || !strings.Contains(err.Error(), "fireAndForget requires a nonempty array") {
			t.Errorf("%s: %v", names, err)
		}
	}
}

func TestAmbiguousParallelReadGroupsAreRefused(t *testing.T) {
	for _, groups := range []string{
		`null`, `{}`, `[]`, `[{}]`,
		`[{"from":"../reads","exports":["a","b"]}]`,
		`[{"from":"@app/reads","exports":["a"]}]`,
		`[{"from":"@app/reads","exports":["a","a"]}]`,
		`[{"from":"@app/reads","exports":["a","bad*"]}]`,
		`[{"from":"@app/reads","exports":["a","b"],"unexpected":true}]`,
	} {
		_, err := loadPolicyText(t, "policy.json", `{"parallelReads":`+groups+`}`)
		if err == nil || !strings.Contains(err.Error(), "parallelReads") {
			t.Errorf("%s: %v", groups, err)
		}
	}
}

func TestScopesRefuseUnstableFieldsAndPrismaOperators(t *testing.T) {
	_, err := loadPolicyText(t, "policy.json", `{"kyselyScopes":{"invoice":{"field":"scope.id"}}}`)
	if err == nil || !strings.Contains(err.Error(), "Invalid kyselyScopes") {
		t.Errorf("a dotted field: %v", err)
	}
	for _, operator := range []string{"AND", "OR", "NOT"} {
		_, err := loadPolicyText(t, "policy.json", `{"prismaScopes":{"orders":{"field":"`+operator+`","export":"tenant","from":"@app/auth"}}}`)
		if err == nil || !strings.Contains(err.Error(), "logical filters") {
			t.Errorf("%s: %v", operator, err)
		}
	}
	if _, err := loadPolicyText(t, "policy.json", `{"drizzleScopes":{"orders":`+scopeEntry+`}}`); err == nil {
		t.Error("a Drizzle scope without its table module is accepted")
	}
}

func TestOnlyAJSONCPolicyFileAcceptsComments(t *testing.T) {
	got, err := loadPolicyText(t, "query-policy.jsonc", "\uFEFF"+`{ /* tenant */ "fireAndForget": ["track"] }`)
	if err != nil || got != `{"fireAndForget":["track"]}` {
		t.Errorf("got %s, %v", got, err)
	}
	for _, test := range []struct{ name, content, problem string }{
		{"query-policy.jsonc", `{ "fireAndForget": ["track"], /* again */ "fireAndForget": ["log"] }`, "Duplicate query policy key"},
		{"query-policy.jsonc", "{\n  /* note */ \"fireAndForget\": nope\n}", "query-policy.jsonc:2:"},
		{"policy.json", "{ // tenant\n  \"fireAndForget\": [\"track\"] }", "Query policy file contains invalid JSON"},
	} {
		if _, err := loadPolicyText(t, test.name, test.content); err == nil || !strings.Contains(err.Error(), test.problem) {
			t.Errorf("%s: %v", test.content, err)
		}
	}
}
