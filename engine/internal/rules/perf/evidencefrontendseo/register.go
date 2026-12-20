package evidencefrontendseo

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-perf-evidence-frontend-seo"

func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookCall,
		Name:  "query-loops/transaction-io#check",
		Unit:  unitID,
		Rules: []string{"external-call-in-transaction", "typeorm-transaction-client-escape"},
		Node:  func(context *rule.Context, node *ast.Node) { Check(node, context) },
	}, rule.Entry{
		Hook:  perf.HookCall,
		Name:  "request/llm-max-tokens#check",
		Unit:  unitID,
		Rules: []string{llmMaxTokensRuleID},
		Node:  func(context *rule.Context, node *ast.Node) { LlmMaxTokensCheck(node, context) },
	}, rule.Entry{
		Hook:  perf.HookNew,
		Name:  "request/llm-sdk-calls#checkLangChainModel",
		Unit:  unitID,
		Rules: []string{llmSdkCallsRuleID},
		Node:  func(context *rule.Context, node *ast.Node) { CheckLangChainModel(node, context) },
	})
}
