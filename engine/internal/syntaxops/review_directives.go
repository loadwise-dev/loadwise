package syntaxops

import (
	"github.com/loadwise-dev/loadwise/engine/internal/finish"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

type reviewDirectivesInput struct {
	File string `json:"file"`
	Text string `json:"text"`
}

type reviewDirective struct {
	RuleID string `json:"ruleId"`
	Line   int    `json:"line"`
}

// reviewDirectives is listReviewDirectives for --report-unused-dismissals, as `check` reads the comments itself.
func reviewDirectives(input reviewDirectivesInput) (any, error) {
	environment := finish.Env{Path: nodepath.Posix}
	directives := []reviewDirective{}
	for _, found := range environment.ListReviewDirectives(input.File, input.Text) {
		directives = append(directives, reviewDirective{RuleID: found.RuleID, Line: found.Line})
	}
	return map[string]any{"directives": directives}, nil
}
