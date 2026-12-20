package migrations

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

func hidePlaceholders(value string) string {
	return replaceWith(placeholderName, value, "${...}")
}

func display(name text, dialect string) string {
	if !name.truthy() {
		return "?"
	}
	return hidePlaceholders(quoteIdentifier(name, dialect))
}

func displaySQL(value text) string {
	return hidePlaceholders(compactSQL(value))
}

func displayTable(operation *migrationOperation, dialect string) string {
	return displayRelation(operation.Table, operation.TableSchema, dialect)
}

func displayRelation(name text, schema text, dialect string) string {
	if dialect == "postgres" && name.truthy() && schema.truthy() {
		return hidePlaceholders(quoteIdent(schema.value) + "." + quoteIdent(name.value))
	}
	return display(name, dialect)
}

// quoteIdent is quoteIdent of lib/performance/db/pg-catalog.ts for the non-empty names it gets here.
func quoteIdent(identifier string) string {
	return `"` + strings.ReplaceAll(identifier, `"`, `""`) + `"`
}

// isExistingTable: most lock, rewrite and constraint rules apply only to tables that existed before the migration.
func isExistingTable(operation *migrationOperation, createdHere bool) bool {
	return operation.Table.truthy() && !createdHere && (operation.assumeTableExists || !containsPlaceholder(operation.Table))
}

// holdsRows: a table emptied by TRUNCATE earlier in the same transaction has no rows to scan, rewrite or wait on.
func holdsRows(operation *migrationOperation) bool {
	return isExistingTable(operation, operation.CreatedInSameUnit) && !operation.EmptiedInSameUnit
}

var (
	createIndexHead = jsre.MustCompile(`^(\s*CREATE\s+(?:UNIQUE\s+)?INDEX)\s+`, "i")
	indexOnClause   = jsre.MustCompile(` ON `, "i")
	dropIndexHead   = jsre.MustCompile(`^(DROP\s+INDEX)\s+`, "i")
	reindexHead     = jsre.MustCompile(`^REINDEX\s+(\w+)`, "i")
)

// concurrentReplace is `value.replace(pattern, '$1 CONCURRENTLY ')`.
func concurrentReplace(pattern *jsre.Regexp, value string) string {
	return pattern.Replace(value, func(match *jsre.Match) string { return match.Groups[1] + " CONCURRENTLY " })
}
