// Port of lib/security/scope/orm-policies.ts.
// The object-filter scope policies, registered with the security analyzer as one module.
package secexposureunit

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/scopedrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/scopemongoose"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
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
