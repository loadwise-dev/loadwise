package schema

import (
	"fmt"
	"slices"
	"strings"
)

// repeatedConstraints remembers, by table key, the statement that first declared each constraint of a table.
type repeatedConstraints map[string]map[string]int

// One script cannot create the same table twice without dropping it first, so a second CREATE TABLE of it is
// the other branch of a choice, such as PostgreSQL or SQLite, or does nothing. The constraints it repeats are
// the same indexes, not more of them.
func withoutRepeatedTables(events []migrationEvent) []migrationEvent {
	first := repeatedConstraints{}
	return slices.DeleteFunc(events, func(event migrationEvent) bool {
		first.forgetRemoved(event)
		return event.createTable && first.repeats(event)
	})
}

// A dropped or renamed table can be created again.
func (first repeatedConstraints) forgetRemoved(event migrationEvent) {
	for _, table := range event.dropTables {
		delete(first, table)
	}
	if rename := event.rename; rename != nil && !rename.index && rename.table == "" {
		delete(first, rename.from)
	}
}

// repeats reports that an earlier statement already declared this constraint on this table.
func (first repeatedConstraints) repeats(event migrationEvent) bool {
	create := event.create
	table := TableKey(create.Table)
	owner := ""
	if event.historyOwner != nil {
		owner = *event.historyOwner
	}
	// The written table name keeps two schemas apart.
	key := strings.ToLower(create.Table) + "\x00" + owner + fmt.Sprint(create.Keys, create.Unique, create.Primary, create.Method)
	if first[table] == nil {
		first[table] = map[string]int{}
	}
	statement, seen := first[table][key]
	if !seen {
		first[table][key] = event.at
	}
	return seen && statement != event.at
}
