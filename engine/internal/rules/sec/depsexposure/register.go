package depsexposure

import (
	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/sec"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

const unitID = "R-sec-deps-exposure"

// entry registers one check of the exposure index under the name the module index gives it in lib/security/analyze.ts.
func entry(hook rule.Hook, name string, ruleID string, check func(node *ast.Node, context *rule.Context)) rule.Entry {
	return rule.Entry{
		Hook:  hook,
		Name:  name,
		Unit:  unitID,
		Rules: []string{ruleID},
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, context)
		},
	}
}

func init() {
	rule.Register(
		entry(sec.HookCall, "exposure/cookies#checkCall", cookiesRuleId, CookiesCheckCall),
		entry(sec.HookCall, "exposure/content-disposition#check", "raw-content-disposition-filename", ContentDispositionCheck),
		entry(sec.HookCall, "exposure/backend-security-mastery#checkCall", expressMissingHelmetRuleID, BackendSecurityMasteryCheckCall),
		entry(sec.HookPropertyAssignment, "exposure/client-env-config#checkConfigProperty", ruleId, CheckConfigProperty),
		entry(sec.HookShorthandPropertyAssignment, "exposure/client-env-config#checkConfigProperty", ruleId, CheckConfigProperty),
		entry(sec.HookPropertyAccess, "exposure/client-env#checkEnvRead", clientEnvRuleId, CheckEnvRead),
		entry(sec.HookElementAccess, "exposure/client-env#checkEnvRead", clientEnvRuleId, CheckEnvRead),
		entry(sec.HookImportSpecifier, "exposure/client-env#checkImportSpecifier", clientEnvRuleId, CheckImportSpecifier),
	)
}
