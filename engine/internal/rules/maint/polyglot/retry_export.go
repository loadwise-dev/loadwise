package polyglot

import "context"

// The standalone `perf polyglot`, `rel polyglot` and `sec polyglot` checks ask for the same compatibility retry the
// maintainability scan runs.

// RetryFile is one file a bundled parser rejected: the rule documents to rescan it with, by index, and what the parser
// reported.
type RetryFile struct {
	Filename string   `json:"filename"`
	Rules    int      `json:"rules"`
	Evidence []*match `json:"evidence"`
}

// RetryMatch is a match of a retried file, at its position in the original.
type RetryMatch struct {
	RuleID  string `json:"ruleId"`
	Message string `json:"message"`
	Range   struct {
		Start position `json:"start"`
	} `json:"range"`
}

// RetryAnswer says what the retry of one file gave: nil matches when the file keeps its parse error.
type RetryAnswer struct {
	Matches []RetryMatch `json:"matches"`
	Error   string       `json:"error,omitempty"`
}

// Retry rescans each file with the ast-grep binary and configuration of the caller's own scan.
func Retry(ctx context.Context, binary, config string, rules []string, files []RetryFile) []RetryAnswer {
	parser := &scan{ctx: ctx, binary: binary, config: config}
	answers := make([]RetryAnswer, len(files))
	for index, file := range files {
		if file.Rules < 0 || file.Rules >= len(rules) {
			answers[index].Error = "A compatibility retry named no rules."
			continue
		}
		matches, err := parser.retryCompatibility(rules[file.Rules], file.Filename, file.Evidence)
		if err != nil {
			answers[index].Error = err.Error()
			continue
		}
		if matches == nil {
			continue
		}
		answers[index].Matches = []RetryMatch{}
		for _, parsed := range matches {
			answer := RetryMatch{RuleID: parsed.RuleID, Message: parsed.Message}
			if parsed.Range.Start != nil {
				answer.Range.Start = *parsed.Range.Start
			}
			answers[index].Matches = append(answers[index].Matches, answer)
		}
	}
	return answers
}
