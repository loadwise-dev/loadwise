package filesindex

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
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
