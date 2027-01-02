package perf

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/ruledata"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestPrismaLoopImpact(t *testing.T) {
	originalHotPath, originalReview := analyzers.HotPathOf, analyzers.RepeatedReviewContext
	t.Cleanup(func() {
		analyzers.HotPathOf, analyzers.RepeatedReviewContext = originalHotPath, originalReview
	})
	analyzers.HotPathOf = func(*rule.Context, *ast.Node) any { return nil }
	analyzers.RepeatedReviewContext = func(*rule.Context, *ast.Node, string) string { return "" }

	const ruleID = "prisma-query-in-loop"
	project := testprogram.New(t, map[string]string{"orders.ts": "query();"})
	file := project.File(t, "orders.ts")
	call := testprogram.Find(file, ast.IsCallExpression)
	context := rule.NewContext(project.Engine.Scan, project.Engine, file, pillar)
	context.Reporter = report
	for _, reason := range []string{evidence.PrismaDependentCreates, evidence.PrismaSerialRowRead} {
		details := rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", reason)
		context.Report(call, ruleID, "Prisma query", "", details)
	}
	findings := context.Findings()
	if len(findings) != 2 {
		t.Fatalf("got %d findings, expected both loop reports", len(findings))
	}
	if _, present := findings[0].Get("impact"); present {
		t.Fatal("limiting concurrency does not collapse dependent writes into one query")
	}
	raw, _ := findings[1].Get("impact")
	impact, ok := raw.(*rule.Object)
	if !ok || impact.String("before") != "N" || impact.Int("after") != 1 || impact.String("unit") != "round trips" {
		t.Fatalf("lost the ordinary loop estimate: %v", raw)
	}
	if ruledata.SourceExample(ruleID, "typescript", "Prisma findUnique() runs once per iteration.") == nil {
		t.Fatal("lost the ordinary Prisma read example")
	}
}
