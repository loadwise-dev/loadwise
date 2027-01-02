package rel

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestAnalyzerRegisteredForReliability(t *testing.T) {
	if pillar != "reliability" {
		t.Fatalf("unexpected pillar %q", pillar)
	}
	if len(order[HookFile]) == 0 {
		t.Fatal("expected reliability checks registered on HookFile")
	}
}

func TestRelativeFilePrefersReportedAs(t *testing.T) {
	ctx := &rule.Context{ReportedAs: "custom/path.ts"}
	if got := RelativeFile(ctx); got != "custom/path.ts" {
		t.Fatalf("RelativeFile() = %q, want %q", got, "custom/path.ts")
	}
}
