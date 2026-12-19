package frontendfrontend2

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
)

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "collections/memory-growth#check", Unit: unitID,
		Rules: []string{cacheRuleID},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "orm/prisma-wide-projection#check", Unit: unitID,
		Rules: []string{wideProjectionRuleID},
		Node:  func(context *rule.Context, call *ast.Node) { PrismaWideProjectionCheck(call, context) },
	}, rule.Entry{
		Hook: perf.HookAssignment, Name: "collections/memory-growth#checkAssignment", Unit: unitID,
		Rules: []string{cacheRuleID},
		Node:  func(context *rule.Context, node *ast.Node) { CheckAssignment(node, context) },
	}, rule.Entry{
		Hook: perf.HookNode, Name: "frontend/frontend-perf#checkFrontendNode", Unit: unitID,
		Rules: []string{
			"react-missing-cleanup", "react-index-as-key", "react-fetch-in-effect-no-abort", "react-inline-object-in-jsx-prop",
			"angular-subscribe-without-cleanup", "angular-default-change-detection", "angular-template-method-call",
			"angular-track-by-index", "vue-v-for-missing-key",
		},
		Node: func(context *rule.Context, node *ast.Node) { CheckFrontendNode(node, context) },
	})
}
