// Port of lib/security/injection/rule-ids.ts.
package injection

// RuleNeeds is one entry of the rule id -> { needs } table: the weakest recognition the rule accepts ('syntax',
// 'import' or 'types'; see bindings.cjs).
type RuleNeeds struct {
	RuleID string
	Needs  string
}

// Default lists the entries in insertion order.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var Default = []RuleNeeds{
	{"code-injection", "syntax"},
	{"command-injection", "import"},
	{"drizzle-sql-raw-dynamic", "import"},
	{"escape-replace-incomplete", "types"},
	{"insecure-deserialization", "import"},
	{"knex-raw-dynamic-text", "import"},
	{"kysely-sql-raw-dynamic", "import"},
	{"ldap-filter-injection", "import"},
	{"mikro-orm-dynamic-query-text", "import"},
	{"mysql-dynamic-query-text", "import"},
	{"mysql-object-placeholder-injection", "import"},
	{"nosql-operator-injection", "import"},
	{"prisma-operator-injection", "import"},
	{"prisma-raw-unsafe-dynamic", "syntax"},
	{"regex-catastrophic-backtracking", "syntax"},
	{"regex-from-input", "syntax"},
	{"request-selected-executable", "import"},
	{"sequelize-dynamic-query-text", "import"},
	{"sqlite-dynamic-query-text", "import"},
	{"template-injection", "import"},
	{"typeorm-dynamic-query-text", "import"},
	{"xpath-injection", "import"},
}
