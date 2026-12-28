package a11ycore

import (
	"encoding/json"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestTemplateReplayUsesJavaScriptOffsets(t *testing.T) {
	const file = "component.vue"
	// Two UTF-16 code units precede the selected image, but four UTF-8 bytes.
	call := &rule.DirectCall{
		Scan:           &rule.Scan{},
		OriginalTarget: file,
		Target:         "/project/" + file,
		Files:          map[string]string{"/project/" + file: "\U0001f333<img><img>"},
		Compiler: map[string]json.RawMessage{
			"dialect": json.RawMessage(`"vue"`),
			"start":   json.RawMessage("2"),
			"end":     json.RawMessage("7"),
		},
	}
	direct := rule.DirectFor("a11y", "templateDocument + checkMarkup")
	if direct == nil {
		t.Fatal("missing template replay")
	}
	findings, err := direct.Run(call)
	if err != nil {
		t.Fatal(err)
	}
	if len(findings) != 1 || findings[0].RuleID() != "a11y-img-missing-alt" || findings[0].File() != file {
		t.Fatalf("expected one missing alt in %s, got %v", file, findings)
	}
}
