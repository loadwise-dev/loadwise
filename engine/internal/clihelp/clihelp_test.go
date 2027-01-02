package clihelp

import (
	"strings"
	"testing"
)

func TestTextAndAliases(t *testing.T) {
	root := Root("https://example.test")
	if !strings.Contains(root, "Documentation: https://example.test") {
		t.Fatalf("Root() missing documentation line: %q", root)
	}
	if got := Text("perf contracts"); got == "" || got != Text("rel contracts") {
		t.Fatalf("expected alias perf contracts to match rel contracts")
	}
	if got := Text("nonexistent-command"); got != "" {
		t.Fatalf("expected empty help for unknown command, got %q", got)
	}
}
