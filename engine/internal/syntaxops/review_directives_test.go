package syntaxops

import (
	"encoding/json"
	"testing"
)

// Expected values are those of listReviewDirectives: a directive counts only as a real line comment.
func TestReviewDirectives(t *testing.T) {
	text := "\uFEFF// loadwise-reviewed floating-promise -- fire and forget\r\nrun();\r\nconst help = `\n// loadwise-reviewed weak-hash -- text\n`;\n/*\n// loadwise-reviewed weak-hash -- block\n*/\n  // loadwise-reviewed weak-hash -- checksum only\nhash();\n"
	payload, err := json.Marshal(map[string]string{"file": "C:/project/job.ts", "text": text})
	if err != nil {
		t.Fatal(err)
	}
	result, err := operation(reviewDirectives)(payload)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	const expected = `{"directives":[{"ruleId":"floating-promise","line":1},{"ruleId":"weak-hash","line":9}]}`
	if string(encoded) != expected {
		t.Fatalf("got %s, want %s", encoded, expected)
	}
}
