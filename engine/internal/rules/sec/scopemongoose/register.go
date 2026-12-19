package scopemongoose

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/sec"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

const unitID = "R-sec-scope-mongoose"

// callEntry registers one `CallExpression` check of a policy module under the name the module index gives it in
// lib/security/analyze.ts.
func callEntry(name string, ruleID string, check model.SecurityCheck) rule.Entry {
	return rule.Entry{
		Hook:  sec.HookCall,
		Name:  name,
		Unit:  unitID,
		Rules: []string{ruleID},
		Node: func(context *rule.Context, node *ast.Node) {
			check(node, &model.SecurityRuleContext{Context: context})
		},
	}
}

func init() {
	rule.Register(
		callEntry("scope/query-policy#checkQueryPolicy", "prisma-scope-unverified", checkQueryPolicy),
		callEntry("scope/mongoose-policy#check", ruleId, check),
		callEntry("scope/sequelize-policy#check", sequelizePolicyRuleId, sequelizePolicyCheck),
		callEntry("scope/typeorm-policy#check", typeormPolicyRuleId, typeormPolicyCheck),
	)
}
