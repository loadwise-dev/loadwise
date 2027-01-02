package orm

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func wrapperQuery(t *testing.T, source string, handlerKind func(*ast.Node) bool) *rule.Finding {
	t.Helper()
	project := testprogram.New(t, map[string]string{
		"service.ts": "export function load() { return prisma.schedule.findMany({ where: { active: true } }); }",
		"route.ts":   "import { load } from './service'; " + source,
	})
	route := project.File(t, "route.ts")
	query := testprogram.Find(project.File(t, "service.ts"), ast.IsCallExpression)
	context := rule.NewContext(project.Engine.Scan, project.Engine, route, "performance")
	context.Reporter = func(context *rule.Context, report rule.Report) {
		finding := rule.NewFinding(context.FileName(), 1, 1, report.RuleID, report.Message)
		finding.Set("contextualReason", report.ContextualReason)
		finding.Assign(report.Details)
		finding.Set("hotPath", rule.NewObject().Set("rank", "request"))
		context.Emit(finding)
	}
	reportServiceQuery(serviceQueryReport{
		node: query, call: testprogram.Find(route, ast.IsCallExpression),
		list:    &ListQuery{Label: "findMany()", ReportNode: callee(query).Name(), RowLimitKey: "take"},
		handler: testprogram.Find(route, handlerKind), context: context,
	})
	if len(context.Findings()) != 1 {
		t.Fatalf("expected one service finding, got %d", len(context.Findings()))
	}
	finding := context.Findings()[0]
	if claims := project.Engine.TakeClaims(); len(claims) != 1 || claims[0] != finding.Claim {
		t.Fatal("the service finding must use the same key as its program claim")
	}
	return finding
}

func TestServiceQueryCallerEvidence(t *testing.T) {
	named := wrapperQuery(t, "export function getSchedules() { return load(); }", ast.IsFunctionDeclaration)
	anonymous := wrapperQuery(t, "export const handler = () => load();", ast.IsArrowFunction)
	for finding, wantNamed := range map[*rule.Finding]bool{named: true, anonymous: false} {
		if finding.Plans == nil {
			t.Fatal("missing service metadata")
		}
		raw, _ := finding.Plans.Get(model.ServiceQueryPlan)
		plan := raw.(*rule.Object)
		flag, _ := plan.Get("named")
		site, _ := plan.Get("site")
		span := site.([]any)
		if flag != wantNamed || span[0] != "findMany()" || span[1].(int) >= span[2].(int) {
			t.Fatal("incorrect caller or span")
		}
	}
	if !strings.Contains(named.String("message"), "from the request handler getSchedules(),") ||
		!strings.Contains(anonymous.String("message"), "from a request handler,") {
		t.Fatal("unexpected service query wording")
	}
}
