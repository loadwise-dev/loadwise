package polyglotcli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/polyglot"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

// The retry itself is the maintainability scan's (polyglot.Retry); this is what rules a standalone file gets.

// The languages whose parse errors can be retried, with the candidate each retry also needs.
var retryCandidates = map[string]string{
	"Java": "",
	"Php":  "",
	"CSharp": `{"id":"csharp-conditional-access-in-error","language":"CSharp","severity":"hint",` +
		`"message":"Candidate for conditional assignment compatibility.",` +
		`"rule":{"kind":"conditional_access_expression","inside":{"kind":"ERROR","stopBy":"end"}}}`,
	// Go 1.26 accepts an expression in `new(expr)`; tree-sitter-go only accepts a type there.
	"Go": `{"id":"go-new-call-candidate","rule":{"kind":"identifier","regex":"^new$"},"language":"Go",` +
		`"severity":"hint","message":"Candidate for grammar compatibility."}`,
	// A space before the parentheses makes them a function type, not the annotation's arguments.
	"Kotlin": `{"id":"kotlin-annotated-function-type-candidate","rule":{"kind":"annotation",` +
		`"regex":"^@[A-Za-z_][\\w.]*\\s+\\("},"language":"Kotlin","severity":"hint",` +
		`"message":"Candidate for grammar compatibility."}`,
	// GNU `__typeof__(&name)`; tree-sitter-c reads typeof as a macro that takes a type.
	"C": `{"id":"c-typeof-address-candidate","rule":{"kind":"identifier","regex":"^(?:__typeof__|__typeof|typeof)$"},` +
		`"language":"C","severity":"hint","message":"Candidate for grammar compatibility."}`,
}

var (
	documentSeparator = jsre.MustCompile(`^---[ \t]*\r?$`, "m")
	documentID        = jsre.MustCompile(`^id:[ \t]*(\S+)`, "m")
	documentIgnores   = jsre.MustCompile(`^ignores:`, "m")
)

// splitDocuments is rule.split(/^---[ \t]*\r?$/m).
func splitDocuments(rules string) []string {
	var documents []string
	for {
		match := documentSeparator.Exec(rules)
		if match == nil {
			return append(documents, rules)
		}
		documents = append(documents, rules[:match.Index])
		rules = rules[match.End():]
	}
}

// ignoresFile reports whether a rule document's ignores list names the file.
func ignoresFile(document, filename string) (bool, error) {
	if !documentIgnores.Test(document) {
		return false, nil
	}
	parsed, err := yamlkit.Parse(document, nil, nil)
	if err != nil {
		return false, err
	}
	metadata, ok := parsed.(*yamlkit.Object)
	if !ok {
		return false, nil
	}
	value, _ := metadata.Get("ignores")
	listed, ok := value.([]any)
	if !ok {
		return false, nil
	}
	var patterns []string
	for _, item := range listed {
		if pattern, isText := item.(string); isText {
			patterns = append(patterns, pattern)
		}
	}
	return system.CreateGlobMatcher(patterns)(filename), nil
}

// retryRules are the rule documents to rescan one file with. Stdin retries have no original path or command-line
// severity flags, so the exclusions of the bundled documents, such as test paths, are applied here.
func (s *scanner) retryRules(language, file string) (string, error) {
	name := strings.ToLower(language)
	// A rule set may cover fewer languages than the scan globs: such a language retries the parse check alone.
	rules, err := observed.ReadFile(filepath.Join(filepath.Dir(s.request.Config), "rules", name+".yml"))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	parseError, err := json.Marshal(map[string]any{
		"id": "polyglot-parse-error-" + name, "language": language, "severity": "warning",
		"rule": map[string]any{"kind": "ERROR"}, "message": "The parser encountered invalid or unsupported syntax.",
	})
	if err != nil {
		return "", err
	}
	filename := system.ToPosixPath(s.request.Env.Resolve(file))
	var enabled []string
	for _, document := range splitDocuments(string(rules)) {
		if strings.TrimSpace(document) == "" {
			continue
		}
		ruleID := ""
		if match := documentID.Exec(document); match != nil {
			ruleID, _ = match.Group(1)
		}
		if slices.Contains(s.request.DisabledRules, ruleID) {
			continue
		}
		ignored, err := ignoresFile(document, filename)
		if err != nil {
			return "", err
		}
		if !ignored {
			enabled = append(enabled, document)
		}
	}
	// A retry can expose a second candidate hidden inside a previous parser error.
	if candidate := retryCandidates[language]; candidate != "" {
		enabled = append(enabled, candidate)
	}
	return strings.Join(append(enabled, string(parseError)), "\n---\n"), nil
}

// retry rescans every rejected file, keeping each line and byte offset.
func (s *scanner) retry(ctx context.Context) (map[string]polyglot.RetryAnswer, error) {
	var names []string
	var rules []string
	var requests []polyglot.RetryFile
	for _, file := range s.files {
		language := ""
		matches := make([]*polyglot.Match, len(s.evidence[file]))
		for index, item := range s.evidence[file] {
			matches[index] = item.match
			if language == "" && isSyntaxError(item.match.RuleID) {
				language = item.match.Language
			}
		}
		if _, retried := retryCandidates[language]; !retried {
			continue
		}
		document, err := s.retryRules(language, file)
		if err != nil {
			return nil, err
		}
		index := slices.Index(rules, document)
		if index < 0 {
			index = len(rules)
			rules = append(rules, document)
		}
		names = append(names, file)
		requests = append(requests, polyglot.RetryFile{Filename: s.request.Env.Resolve(file), Rules: index, Evidence: matches})
	}
	answers := map[string]polyglot.RetryAnswer{}
	if len(requests) == 0 {
		return answers, nil
	}
	for index, answer := range polyglot.Retry(ctx, s.binary, s.request.Config, rules, requests) {
		answers[names[index]] = answer
	}
	return answers, nil
}
