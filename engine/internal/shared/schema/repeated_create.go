package schema

import (
	"fmt"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

type statementCount struct {
	at, count int
}

type constraintGroup struct {
	current, selected statementCount
}

type repeatedConstraints map[string]map[string]*constraintGroup

var searchPathName = jsre.MustCompile("search_path", "i")

// MentionsSearchPath keeps the migration reader and index comparison in sync on mixed-case SQL settings.
func MentionsSearchPath(text string) bool {
	return searchPathName.Test(text)
}

// One script cannot create the same table twice without dropping it first, so a second CREATE TABLE of it is
// the other branch of a choice, such as PostgreSQL or SQLite, or does nothing. The constraints it repeats are
// the same indexes, not more of them.
func withoutRepeatedTables(events []migrationEvent, text string) []migrationEvent {
	// The index comparison uses each statement's position to resolve its active schema and template
	// branch. Discarding a declaration here would lose the constraint in that schema or branch.
	if len(events) < 2 || strings.Contains(text, "{{") || MentionsSearchPath(text) {
		return events
	}
	// A non-unique index may be a prefix of a longer index in just one branch.
	if slices.ContainsFunc(events, func(event migrationEvent) bool { return event.createTable && !event.create.Unique }) {
		return events
	}
	groups := repeatedConstraints{}
	choices := make([]*constraintGroup, len(events))
	for i, event := range events {
		groups.forgetRemoved(event)
		if event.createTable {
			choices[i] = groups.observe(event)
		}
	}
	kept := events[:0]
	for i, event := range events {
		if choices[i] == nil || event.at == choices[i].selected.at {
			kept = append(kept, event)
		}
	}
	clear(events[len(kept):])
	return kept
}

// A dropped or renamed table can be created again.
func (groups repeatedConstraints) forgetRemoved(event migrationEvent) {
	for _, table := range event.dropTables {
		delete(groups, table)
	}
	if rename := event.rename; rename != nil && !rename.index && rename.table == "" {
		delete(groups, rename.from)
	}
}

// Keep the statement declaring the most constraints on these keys, including any duplicates.
// A primary key and UNIQUE on the same columns may share an index only within one statement.
func (groups repeatedConstraints) observe(event migrationEvent) *constraintGroup {
	create := event.create
	table := TableKey(create.Table)
	owner := ""
	if event.historyOwner != nil {
		owner = *event.historyOwner
	}
	// The written table name keeps two schemas apart.
	key := strings.ToLower(create.Table) + "\x00" + owner + fmt.Sprint(create.Keys, create.Method)
	if groups[table] == nil {
		groups[table] = map[string]*constraintGroup{}
	}
	group := groups[table][key]
	if group == nil {
		group = &constraintGroup{}
		groups[table][key] = group
	}
	if group.current.at != event.at {
		group.current = statementCount{at: event.at}
	}
	group.current.count++
	if group.current.count > group.selected.count {
		group.selected = group.current
	}
	return group
}
