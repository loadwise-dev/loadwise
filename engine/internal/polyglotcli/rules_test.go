package polyglotcli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

// Documents of the rule files that only give the scan evidence or a parse error; no finding carries their id as a rule.
var helperRules = []string{"polyglot-parse-error-kotlin", "polyglot-parse-error-php", "polyglot-parse-error-ruby",
	"ruby-active-record-model-evidence", "java-des-cipher-mode-evidence"}

var languagePrefixes = []string{"python-", "go-", "java-", "csharp-", "rust-", "ruby-", "php-", "kotlin-"}

// declaredRules are the ids of a pillar's rule files; every document must parse and name its id and language.
func declaredRules(t *testing.T, pillar string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(packageRoot, "polyglot", pillar, "rules", "*.yml"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no rule files: %v", err)
	}
	var ids []string
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, document := range splitDocuments(string(content)) {
			if strings.TrimSpace(document) == "" {
				continue
			}
			parsed, err := yamlkit.Parse(document, nil, nil)
			rule, isObject := parsed.(*yamlkit.Object)
			if err != nil || !isObject {
				t.Fatalf("%s does not load: %v\n%s", file, err, document)
			}
			id, _ := rule.Get("id")
			name, isText := id.(string)
			if !isText || !rule.Has("language") || !rule.Has("rule") {
				t.Fatalf("%s: a rule without id, language or rule:\n%s", file, document)
			}
			ids = append(ids, name)
		}
	}
	return ids
}

func TestRulesAreRegisteredAndDocumented(t *testing.T) {
	registry := data.Get().Rules
	seen := map[string]string{}
	for _, pillar := range []string{Performance, Reliability, Security} {
		declared := declaredRules(t, pillar)
		for _, id := range declared {
			if slices.Contains(helperRules, id) {
				continue
			}
			if other, duplicate := seen[id]; duplicate {
				t.Errorf("%s is declared in %s and again in %s", id, other, pillar)
			}
			seen[id] = pillar
			if _, registered := registry.Pillars[pillar].ImpactByRule[id]; !registered ||
				!slices.Contains(registry.ConfiguredRuleIDs, id) {
				t.Errorf("%s is not registered for %s", id, pillar)
			}
			if _, err := os.Stat(filepath.Join(packageRoot, "docs", "rules", pillar, id+".md")); err != nil {
				t.Errorf("%s has no documentation: %v", id, err)
			}
		}
		for id := range registry.Pillars[pillar].ImpactByRule {
			if slices.ContainsFunc(languagePrefixes, func(prefix string) bool { return strings.HasPrefix(id, prefix) }) &&
				!slices.Contains(declared, id) {
				t.Errorf("%s is registered for %s and has no rule", id, pillar)
			}
		}
	}
}

// ast-grep refuses a configuration with a rule it cannot compile, or with an id two of its rules share.
func TestEveryRuleSetLoads(t *testing.T) {
	requireAstGrep(t)
	directory := project(t, map[string]string{"empty.py": ""})
	for _, pillar := range []string{Performance, Reliability, Security} {
		if output := execute(directory, pillar, ".", "--json"); output.Code != 0 {
			t.Errorf("%s: %d %s", pillar, output.Code, output.Stderr)
		}
	}
}
