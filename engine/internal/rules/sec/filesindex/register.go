package filesindex

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/injectionrequestforgery"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// CheckSsrfRedirectCall, CheckMercuriusBatching and CheckUnsafeEvalLibraryCall are registered by the unit that ports
// phase5-rules. Only the pg dynamic query checks register here.
func init() {
	rule.Register(rule.Entry{
		Hook:  sec.HookCall,
		Name:  "pg-dynamic-query#check",
		Unit:  "R-sec-files-index",
		Rules: []string{"pg-dynamic-query-text"},
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, injectionrequestforgery.SecurityContextOf(context))
		},
	})
}
