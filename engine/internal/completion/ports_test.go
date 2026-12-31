package completion

import (
	"regexp"
	"strings"
	"testing"
)

// The cases of test/shared/completion-shells.test.ts.
func testModel() *model {
	return &model{
		commands: []string{"check", "fix", "explain"},
		checkers: []string{"perf", "performance", "rel", "reliability"},
		scopes: []namedScope{
			{"", scope{Options: []string{"--help", "--report-crashes", "--only"}, Subcommands: []string{"check", "fix", "explain"},
				Operands: "directory", CheckerOptions: []string{"--only"}}},
			{"check", scope{Options: []string{"--help", "--only", "--config"}, Paths: []string{"--config"},
				Operands: "directory", CheckerOptions: []string{"--only"}}},
			{"agent history", scope{Options: []string{"--json"}, PositionalCheckers: true}},
		},
	}
}

func TestZshAndFishCarryWhatBashDoes(t *testing.T) {
	bash := lineScript("bash", "", testModel())
	word := regexp.MustCompile(`--[a-z][a-z0-9-]*|\b(?:check|fix|explain|perf|performance|rel|reliability)\b`)
	words := map[string]bool{}
	for _, found := range word.FindAllString(bash, -1) {
		words[found] = true
	}
	if len(words) <= 8 {
		t.Fatalf("bash: %v", words)
	}
	for shell, script := range map[string]string{"zsh": lineScript("zsh", "scope_", testModel()), "fish": fishScript(testModel())} {
		for expected := range words {
			if !strings.Contains(script, expected) {
				t.Errorf("%s is missing %s", shell, expected)
			}
		}
		if !strings.Contains(script, "agent history") {
			t.Errorf("%s has no agent history scope", shell)
		}
	}
}

func TestZshAndFishScriptDetails(t *testing.T) {
	zsh, fish := lineScript("zsh", "scope_", testModel()), fishScript(testModel())
	// The option name and earlier list items are removed from PREFIX before checker names are offered.
	if !regexp.MustCompile(`compset -P '\*\[=,\]'\n\s+compadd -- "\$\{reply\[@\]\}"`).MatchString(zsh) ||
		strings.Contains(zsh, "compadd -P") {
		t.Error("zsh checker names")
	}
	// A file named like --name=value stays as it is after the option separator.
	if !strings.Contains(zsh, `if [[ "$end_of_options" == false && "$current" == --*=* ]]`) {
		t.Error("zsh after the option separator")
	}
	if !strings.Contains(fish, "if test $end_of_options = false; and string match -q -r -- '^--[^=]+='") {
		t.Error("fish after the option separator")
	}
	// zsh reserves these names as special parameters.
	if regexp.MustCompile(`(?:^|\s)(?:options|path)=`).MatchString(zsh) || !strings.Contains(zsh, "compdef _loadwise loadwise") ||
		!strings.Contains(zsh, "scope_options='--help --only --config'") {
		t.Error("zsh registration")
	}
	if !strings.Contains(fish, "complete -c loadwise -f -a '(__loadwise_complete)'") ||
		!strings.Contains(fish, "case 'agent history'") {
		t.Error("fish registration")
	}
}
