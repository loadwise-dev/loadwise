// Rule ids of the dependency scan and what each needs.
package secmisc

// RuleNeeds is one entry of a rule id -> { needs } table: the weakest recognition the rule accepts ('syntax', 'import'
// or 'types'; see bindings.cjs).
type RuleNeeds struct {
	RuleID string
	Needs  string
}

// Default lists the entries in insertion order. This rule reads the lockfile, not source, and is reported by `loadwise
// sec deps`, so no source recognition applies.
// Keep sorted by rule id; test/shared/registry-order.test.ts checks it.
var Default = []RuleNeeds{
	{"dependency-known-vulnerability", "syntax"},
}
