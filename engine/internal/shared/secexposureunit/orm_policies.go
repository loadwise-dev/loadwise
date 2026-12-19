// Port of lib/security/scope/orm-policies.ts.
// The object-filter scope policies, registered with the security analyzer as one module.
package secexposureunit

import (
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/scopedrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/sec/scopemongoose"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// ormPoliciesModule is `import * as ormPolicies` of analyze.ts: the `checks` table of orm-policies.ts, the call
// expression checks of knex, mikro-orm, mongodb, mongoose, sequelize and typeorm policies, in that order.
func ormPoliciesModule() model.SecurityCheckModule {
	table := newCheckTable()
	table.addFrom("CallExpression",
		&scopedrizzle.KnexPolicyNamespace,
		&scopedrizzle.MikroOrmPolicyNamespace,
		&scopedrizzle.MongodbPolicyNamespace,
		&scopemongoose.MongoosePolicyNamespace,
		&scopemongoose.SequelizePolicyNamespace,
		&scopemongoose.TypeormPolicyNamespace,
	)
	return table.module()
}
