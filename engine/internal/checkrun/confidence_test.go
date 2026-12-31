package checkrun

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/data"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
)

func explained(members ...jsv.Member) *jsv.Object {
	finding := jsv.NewObject(members...)
	explainFinding(finding)
	return finding
}

func TestExplainFindingDescribesTheEvidence(t *testing.T) {
	rule := func(id string) jsv.Member { return jsv.Member{Key: "ruleId", Value: id} }
	mock := explained(rule("unused-export"), jsv.Member{Key: "file", Value: "src/data.mock.ts"})
	if !strings.Contains(mock.Str("verify"), "specific fixture") || mock.Str("confidence") != "likely" {
		t.Error("mock export", jsv.MustStringify(mock, 0))
	}
	counted := explained(rule("large-module"))
	if counted.Str("confidence") != "confirmed" || !strings.Contains(counted.Str("verify"), "limit") {
		t.Error("counted", jsv.MustStringify(counted, 0))
	}
	contextual := explained(rule("large-module"), jsv.Member{Key: "contextualReason", Value: "Generated module"})
	if contextual.Str("confidence") != "possible" || contextual.Str("confidenceReason") != "Generated module" {
		t.Error("contextual", jsv.MustStringify(contextual, 0))
	}
}

func TestExplainFindingKeepsARuleConfirmationThroughDefaultHiding(t *testing.T) {
	confirmed := func(contextualReason string) *jsv.Object {
		return explained(jsv.Member{Key: "ruleId", Value: "open-redirect"}, jsv.Member{Key: "confidence", Value: "confirmed"},
			jsv.Member{Key: "confidenceReason", Value: "The target is request data."},
			jsv.Member{Key: "contextualReason", Value: contextualReason})
	}
	hidden := confirmed(data.Get().Rules.UnprovenRuleReason)
	if hidden.Str("confidence") != "confirmed" || hidden.Str("confidenceReason") != "The target is request data." || hidden.Str("verify") == "" {
		t.Error("default hiding", jsv.MustStringify(hidden, 0))
	}
	doubted := confirmed("The redirect is in a test file.")
	if doubted.Str("confidence") != "possible" || doubted.Str("confidenceReason") != "The redirect is in a test file." {
		t.Error("site reason", jsv.MustStringify(doubted, 0))
	}
}
