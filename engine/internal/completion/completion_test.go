package completion

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

func scopeNamed(t *testing.T, built *model, name string) scope {
	t.Helper()
	for _, named := range built.scopes {
		if named.name == name {
			return named.scope
		}
	}
	t.Fatalf("no scope %q", name)
	return scope{}
}

func TestModelFromHelpTexts(t *testing.T) {
	built := buildModel()
	cases := []struct {
		scope, option, child, operands, path string
	}{
		{"", "--report-crashes", "explain", "directory", "--config"},
		{"check", "--changed-since", "", "directory", "--baseline"},
		{"perf", "-p", "traces", "file", "--schema"},
		{"agent verdicts", "--json", "revoke", "", ""},
		{"completion", "--help", "powershell", "", ""},
		{"rel migrations", "--dialect", "", "file", "--baseline"},
		{"rel polyglot", "--json", "", "file", "--loadwise-config"},
		{"rel contracts", "--json", "", "", "--loadwise-config"},
		{"fix", "--unsafe-fixes", "", "directory", "--recipe"},
		{"perf plan", "--json", "", "file", ""},
	}
	for _, check := range cases {
		found := scopeNamed(t, built, check.scope)
		if !slices.Contains(found.Options, check.option) || check.child != "" && !slices.Contains(found.Subcommands, check.child) ||
			found.Operands != check.operands || check.path != "" && !slices.Contains(found.Paths, check.path) {
			t.Errorf("%q: %+v", check.scope, found)
		}
	}
}

func TestScripts(t *testing.T) {
	for _, shell := range shellNames() {
		script, err := Run([]string{shell})
		if err != nil || strings.Contains(script, "@ SCOPE@") || strings.Contains(script, "@COMMANDS@") ||
			strings.Contains(script, "@CHECKERS@") || strings.Contains(script, "@CRASH@") || !strings.Contains(script, "rel migrations") {
			t.Errorf("%s: %v\n%s", shell, err, script)
		}
	}
	script, _ := Run([]string{"powershell"})
	_, encodedModel, _ := strings.Cut(script, "$loadwise = @'\n")
	encodedModel, _, _ = strings.Cut(encodedModel, "\n")
	var decoded map[string]any
	if err := json.Unmarshal([]byte(encodedModel), &decoded); err != nil || decoded["crashFlag"] != crashFlag {
		t.Errorf("powershell model: %v\n%s", err, encodedModel)
	}
}

func TestCommandLine(t *testing.T) {
	if output, err := Run([]string{"--help"}); err != nil || !strings.HasPrefix(output, "Usage: loadwise completion <bash|zsh|fish|powershell>\n") {
		t.Errorf("--help: %v %q", err, output)
	}
	for _, args := range [][]string{nil, {"tcsh"}, {"bash", "zsh"}, {"--bogus"}} {
		if _, err := Run(args); err == nil || !strings.HasPrefix(err.Error(), "Usage: loadwise completion") {
			t.Errorf("%q: %v", args, err)
		}
	}
}
