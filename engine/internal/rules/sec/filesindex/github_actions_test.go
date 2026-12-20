package filesindex

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

const issueWorkflowHead = "on: issues\njobs:\n  triage:\n    runs-on: ubuntu-latest\n    steps:\n"

func TestCheckGithubActionsReportsUTF16Columns(t *testing.T) {
	// The emoji is two UTF-16 units and four UTF-8 bytes; the column counts UTF-16 units, as JavaScript does.
	text := issueWorkflowHead + "      - run: echo \"😀 ${{ github.event.issue.title }}\"\n"
	findings := CheckGithubActions(".github/workflows/triage.yml", text, nil)
	if len(findings) != 1 {
		t.Fatalf("want 1 finding, got %d", len(findings))
	}
	finding := findings[0]
	if finding.RuleID() != ruleScriptInjection || finding.Line() != 6 || finding.Column() != 23 {
		t.Fatalf("want %s at 6:23, got %s at %d:%d", ruleScriptInjection, finding.RuleID(), finding.Line(), finding.Column())
	}
}

func TestCheckGithubActionsIgnoresNumericEventField(t *testing.T) {
	text := issueWorkflowHead + "      - run: echo \"${{ github.event.issue.number }}\"\n"
	if findings := CheckGithubActions(".github/workflows/triage.yml", text, nil); len(findings) != 0 {
		t.Fatalf("want no findings, got %d", len(findings))
	}
}

func TestCheckGithubActionsUnpinnedAction(t *testing.T) {
	text := issueWorkflowHead + "      - uses: someone/action@main\n      - uses: someone/action@0123456789abcdef0123456789abcdef01234567\n"
	findings := CheckGithubActions(".github/workflows/triage.yml", text, nil)
	if len(findings) != 1 || findings[0].RuleID() != ruleUnpinnedAction || findings[0].Line() != 6 || findings[0].Column() != 15 {
		t.Fatalf("want one %s at 6:15, got %d findings", ruleUnpinnedAction, len(findings))
	}
	if _, hasReason := findings[0].Get("contextualReason"); hasReason {
		t.Fatal("a third-party branch ref has no contextual reason")
	}
	notRun := &model.WorkflowRepository{RunsWorkflows: false, LockedRefs: jskit.NewSet[string]()}
	findings = CheckGithubActions(".github/workflows/triage.yml", text, notRun)
	if reason, _ := findings[0].Get("contextualReason"); reason != notRunReason {
		t.Fatalf("want the not-run reason, got %v", reason)
	}
	if findings := CheckGithubActions("docs/triage.yml", text, nil); len(findings) != 0 {
		t.Fatalf("a file outside .github/workflows is not checked, got %d findings", len(findings))
	}
}
