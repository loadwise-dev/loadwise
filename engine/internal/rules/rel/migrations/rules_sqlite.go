package migrations

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

type transactionOutcome struct {
	rolledBack         bool
	hasForeignKeyCheck bool
	checkIndex         int
	checkSchema        string
}

func transactionOutcomes(operations []*migrationOperation) map[int]*transactionOutcome {
	outcomes := map[int]*transactionOutcome{}
	start := -1
	foreignKeysDisabled := false
	for index, operation := range operations {
		if operation.Kind == "unparsed" {
			start = -1
			foreignKeysDisabled = false
		}
		// SQLite ignores writes to foreign_keys while a transaction is active.
		if operation.SqliteForeignKeys.truthy() && !operation.InTransaction {
			foreignKeysDisabled = operation.SqliteForeignKeys.is("disabled")
		}
		if operation.Kind == "transaction-begin" {
			if start == -1 {
				start = index
			} else {
				start = -1
			}
		}
		if operation.Kind != "transaction-end" || start == -1 {
			continue
		}
		outcome := &transactionOutcome{rolledBack: operation.TransactionRollback}
		check := operations[index-1].SqliteForeignKeyCheck
		var restoration *migrationOperation
		if index+1 < len(operations) {
			restoration = operations[index+1]
		}
		if foreignKeysDisabled && check.truthy() && restoration != nil && restoration.SqliteForeignKeys.is("enabled") && !restoration.InTransaction {
			outcome.hasForeignKeyCheck = true
			outcome.checkIndex = index - 1
			outcome.checkSchema = check.value
		}
		for current := start + 1; current < index; current++ {
			outcomes[current] = outcome
		}
		start = -1
	}
	return outcomes
}

func operationAt(operations []*migrationOperation, index int) *migrationOperation {
	if index < 0 || index >= len(operations) {
		return nil
	}
	return operations[index]
}

func copiesRowsBeforeSwap(operations []*migrationOperation, index int, namedColumns bool) bool {
	created := operationAt(operations, index-2)
	copied := operationAt(operations, index-1)
	original := operations[index]
	swapped := operationAt(operations, index+1)
	if created == nil || created.Kind != "create-table" || created.CreateIfAbsent ||
		swapped == nil || swapped.Kind != "rename-table" ||
		copied == nil || copied.sqliteTableKeys == nil || copied.SqliteCopyNamesColumns != namedColumns {
		return false
	}
	if created.SqliteMayDiscardRows || created.sqliteTableKeys == nil || original.sqliteTableKeys == nil || swapped.sqliteTableKeys == nil {
		return false
	}
	replacement := created.sqliteTableKeys.table
	originalKey := original.sqliteTableKeys.table
	return replacement != originalKey &&
		copied.sqliteTableKeys.table == replacement &&
		swapped.sqliteTableKeys.table == replacement &&
		copied.sqliteTableKeys.copyFrom == originalKey &&
		swapped.sqliteTableKeys.renamedTo == originalKey
}

// namedRebuildReason: Prisma and drizzle-kit rebuild tables this way, without an explicit transaction or
// foreign_key_check.
const namedRebuildReason = "This drop is part of a table rebuild that copies every row into the replacement before swapping it in. Columns left out of the copy are discarded."

func checkSqliteUnit(unit *unit) []*rule.Finding {
	findings := sqliteUnitFindings(unit)
	for _, finding := range findings {
		finding.Set("dialect", "sqlite")
	}
	return findings
}

func sqliteUnitFindings(unit *unit) []*rule.Finding {
	operations := unit.operations
	outcomes := transactionOutcomes(operations)
	findings := []*rule.Finding{}
	for index, operation := range operations {
		before := compactSQL(operation.SQL)
		if operation.Kind == "unparsed" {
			message := "This SQLite statement is outside the supported migration safety syntax. Review it separately."
			findings = append(findings, createFinding(operation, "migration-unparsed", findingText{
				message: message, suggestion: message, before: before,
				after: "Review this statement with the SQLite version in use.",
			}))
			continue
		}
		outcome := outcomes[index]
		if (outcome != nil && outcome.rolledBack) || !operation.Table.truthy() || operation.CreatedInSameUnit {
			continue
		}
		var parts []string
		for _, name := range []text{operation.TableSchema, operation.Table} {
			if name.kind != undefinedText {
				parts = append(parts, quoteIdentifier(name, "sqlite"))
			}
		}
		tableName := strings.Join(parts, ".")
		if operation.Kind == "drop-table" && outcome != nil && outcome.hasForeignKeyCheck &&
			outcome.checkIndex > index+1 &&
			operation.sqliteTableKeys != nil &&
			tableKey(operation.Table, "sqlite", someText(outcome.checkSchema)) == operation.sqliteTableKeys.table &&
			copiesRowsBeforeSwap(operations, index, false) {
			continue
		}
		if operation.Kind == "drop-table" || operation.Kind == "drop-column" {
			target := "table " + tableName
			if operation.Kind == "drop-column" {
				target = "column " + quoteIdentifier(operation.ColumnName, "sqlite") + " of " + tableName
			}
			suggestion := "Keep the old data until a verified migration copies the rows and completes the swap within one transaction."
			finding := createFinding(operation, "migration-breaking-drop", findingText{
				message:    "Dropping " + target + " can discard existing data. " + suggestion,
				suggestion: suggestion,
				before:     before,
				after:      "-- Copy and verify the existing data before dropping it.",
			})
			if operation.Kind == "drop-table" && copiesRowsBeforeSwap(operations, index, true) {
				finding.Set("contextualReason", namedRebuildReason)
			}
			findings = append(findings, finding)
		}
		if operation.Kind == "rename-table" || operation.Kind == "rename-column" {
			suggestion := "Coordinate the rename with readers and writers still using the old name."
			findings = append(findings, createFinding(operation, "migration-breaking-rename", findingText{
				message:    "Renaming an existing SQLite table or column in " + tableName + " can break callers. " + suggestion,
				suggestion: suggestion,
				before:     before,
				after:      "-- Migrate callers before renaming the existing table or column.",
			}))
		}
	}
	return findings
}
