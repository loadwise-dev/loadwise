package rel

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

func TestAnalyzerRegisteredForReliability(t *testing.T) {
	analyzer := rule.AnalyzerFor("reliability")
	if analyzer == nil || analyzer.AnalyzeFile == nil || len(analyzer.Order[HookFile]) == 0 {
		t.Fatalf("expected reliability checks registered on HookFile, got %+v", analyzer)
	}
}

func TestRelativeFilePrefersReportedAs(t *testing.T) {
	ctx := &rule.Context{ReportedAs: "custom/path.ts"}
	if got := RelativeFile(ctx); got != "custom/path.ts" {
		t.Fatalf("RelativeFile() = %q, want %q", got, "custom/path.ts")
	}
}
