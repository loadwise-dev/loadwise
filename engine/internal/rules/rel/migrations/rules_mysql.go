package migrations

import "github.com/loadwise-dev/loadwise/engine/internal/rule"

// MySQL 8.x rules over tokenizer-recognized statements. Unrecognized statements were skipped, not guessed.

var copyReasons = map[string]string{
	"alter-column-type": "changes a column definition (`MODIFY`/`CHANGE`)",
	"drop-primary-key":  "drops the primary key",
	"convert-charset":   "converts the table's character set",
}

// isSameStatement: operations of one statement are adjacent. Offsets restart in every raw query string, and builder
// calls have none, so only neighbours with the same statement text and offset belong together.
func isSameStatement(previous *migrationOperation, operation *migrationOperation) bool {
	return previous != nil && operation.StatementStart.set && previous.StatementStart.same(operation.StatementStart) &&
		previous.SQL == operation.SQL
}

func groupByStatement(operations []*migrationOperation) [][]*migrationOperation {
	var groups [][]*migrationOperation
	for index := range operations {
		if count := len(groups); count > 0 {
			current := groups[count-1]
			if isSameStatement(current[len(current)-1], operations[index]) {
				groups[count-1] = append(current, operations[index])
				continue
			}
		}
		groups = append(groups, operations[index:index+1:index+1])
	}
	return groups
}

func copyReason(statement []*migrationOperation) (reason string, cause *migrationOperation) {
	first := statement[0]
	if first.Algorithm.is("COPY") {
		return "requests `ALGORITHM=COPY`", first
	}
	// With an explicit INSTANT or INPLACE algorithm MySQL rejects a change it cannot do that way instead of copying
	// the table.
	if first.Algorithm.is("INSTANT") || first.Algorithm.is("INPLACE") {
		return "", nil
	}
	for _, operation := range statement {
		if reason, ok := copyReasons[operation.Kind]; ok {
			return reason, operation
		}
	}
	return "", nil
}

func tableCopy(statement []*migrationOperation) *rule.Finding {
	first := statement[0]
	if !isExistingTable(first, first.CreatedInSameUnit) {
		return nil
	}
	reason, cause := copyReason(statement)
	if cause == nil {
		return nil
	}
	table := display(first.Table, "mysql")
	fix := "Use an online schema change tool (`gh-ost` or `pt-online-schema-change`), or add a new column, backfill in batches and swap"
	return createFinding(cause, "migration-mysql-table-copy", findingText{
		message:    "`" + displaySQL(first.SQL) + "` " + reason + ", which MySQL does with `ALGORITHM=COPY`: it rebuilds `" + table + "` and blocks writes until the copy finishes. " + fix + ". Changing only a default or appending `ENUM` values can be instant; state `ALGORITHM=INSTANT` to have MySQL prove it.",
		suggestion: fix + ".",
		before:     displaySQL(first.SQL),
		after:      `gh-ost --alter="..." --table=` + first.Table.String(),
	})
}

func isOnlineSafe(operation *migrationOperation) bool {
	return operation.Algorithm.is("INSTANT") || operation.Lock.is("NONE")
}

func onlineClause(operation *migrationOperation) string {
	if operation.StatementKind.is("create-index") {
		return " ALGORITHM=INPLACE LOCK=NONE"
	}
	return ", ALGORITHM=INPLACE, LOCK=NONE"
}

func lockUnspecified(statement []*migrationOperation) *rule.Finding {
	first := statement[0]
	if !(first.StatementKind.is("alter-table") || first.StatementKind.is("create-index")) ||
		!isExistingTable(first, first.CreatedInSameUnit) || isOnlineSafe(first) {
		return nil
	}
	allRenames := true
	for _, operation := range statement {
		allRenames = allRenames && operation.Kind == "rename-table"
	}
	if allRenames {
		return nil
	}
	return createFinding(first, "migration-mysql-lock-unspecified", findingText{
		message:    "`" + displaySQL(first.SQL) + "` does not state `ALGORITHM` and `LOCK`, so MySQL silently falls back to copying `" + display(first.Table, "mysql") + "` and blocking writes when it cannot alter in place. State `ALGORITHM=INPLACE, LOCK=NONE` so MySQL fails instead of silently copying the table. `ALGORITHM=INSTANT` also works for changes that support it, such as adding a column on MySQL 8.0.29+.",
		suggestion: "State `ALGORITHM=INPLACE, LOCK=NONE`.",
		before:     displaySQL(first.SQL),
		after:      displaySQL(first.SQL) + onlineClause(first),
	})
}

func mysqlNotNullWithoutDefault(operation *migrationOperation, _ *unit, _ *postgresRegistry) *rule.Finding {
	if operation.Kind != "add-column" || !operation.NotNull || operation.HasDefault || operation.Serial {
		return nil
	}
	if !isExistingTable(operation, operation.CreatedInSameUnit) {
		return nil
	}
	column := display(operation.ColumnName, "mysql")
	fix := "Add an explicit `DEFAULT`, or add it nullable and enforce it once every running version writes it"
	return createFinding(operation, "migration-not-null-without-default", findingText{
		message:    "`ADD COLUMN " + column + " ... NOT NULL` has no default, so MySQL fills existing rows of `" + display(operation.Table, "mysql") + "` with the type's implicit default (`0`, `''`), and app versions still running that insert without `" + operation.ColumnName.String() + "` fail in strict mode (\"doesn't have a default value\"). " + fix + ". Check that the implicit value is a correct value for old rows.",
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL),
		after:      "ADD COLUMN " + column + " ... NOT NULL DEFAULT <value>",
	})
}

// checkMysqlUnit runs the rules over a unit whose operations annotateUnit already annotated.
func checkMysqlUnit(unit *unit) []*rule.Finding {
	findings := []*rule.Finding{}
	shared := []operationRule{breakingDrop, breakingRename, mysqlNotNullWithoutDefault}
	for _, operation := range unit.operations {
		for _, check := range shared {
			if finding := check(operation, unit, nil); finding != nil {
				findings = append(findings, finding)
			}
		}
	}
	for _, statement := range groupByStatement(unit.operations) {
		finding := tableCopy(statement)
		if finding == nil {
			finding = lockUnspecified(statement)
		}
		if finding != nil {
			findings = append(findings, finding)
		}
	}
	return sortFindings(findings)
}
