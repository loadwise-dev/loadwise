package filesindex

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/sec"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// The inline arrows of phase5-rules.ts call CheckSsrfRedirectCall, CheckMercuriusBatching and
// CheckUnsafeEvalLibraryCall, so the unit that ports phase5-rules registers them. Only pg-dynamic-query.ts is a module
// of registeredModules in analyze.ts.
func init() {
	rule.Register(rule.Entry{
		Hook:  sec.HookCall,
		Name:  "pg-dynamic-query#check",
		Unit:  "R-sec-files-index",
		Rules: []string{"pg-dynamic-query-text"},
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, &model.SecurityRuleContext{Context: context})
		},
	})
}
