package frontendfrontend2

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func init() {
	rule.RegisterDirect(rule.Direct{
		Checker: "perf", Entry: "checkFrontendFile", Unit: unitID,
		Run: func(call *rule.DirectCall) ([]*rule.Finding, error) {
			if call.Context == nil || call.Context.Checker == nil {
				return nil, rule.Unsupported("checkFrontendFile needs a source file and type checker")
			}
			CheckFrontendFile(call.Context.File, call.Context)
			return call.Context.Findings(), nil
		},
	})
	rule.Register(rule.Entry{
		Hook: perf.HookCall, Name: "collections/memory-growth#check", Unit: unitID,
		Rules: []string{cacheRuleID, "whole-payload-in-memory"},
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
			"angular-track-by-index", "vue-v-for-missing-key", "vue-watch-missing-cleanup",
			"react-component-defined-in-component", "react-unthrottled-input-fetch", "angular-ngfor-missing-trackby",
			"angular-missing-cleanup", "lit-missing-cleanup", "solid-missing-cleanup", "svelte-missing-cleanup",
			"frontend-barrel-heavy-import", "frontend-navigation-without-link", "frontend-render-blocking-script",
			"dom-layout-thrashing", "dom-listener-without-cleanup", "dom-unthrottled-scroll-resize",
		},
		Node: func(context *rule.Context, node *ast.Node) { CheckFrontendNode(node, context) },
	})
}
