package evidencefrontendseo

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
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
