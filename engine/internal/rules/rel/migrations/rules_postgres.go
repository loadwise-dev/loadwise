package migrations

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// PostgreSQL >= 12 migration rules. Each finding reads: observation, fix (snippets in backticks), caveat.

type operationRule func(operation *migrationOperation, unit *unit, registry *postgresRegistry) *rule.Finding

const lockTimeoutStatement = "SET lock_timeout = '5s';"

var nonTransactionalHow = map[string]string{
	"prisma8":   "outside Prisma 8 before applying the migration, because even a single statement runs in a transaction. Verify the result and reconcile the migration plan so it does not repeat the operation",
	"prisma":    "in a migration file containing only this statement, because Prisma runs a multi-statement file in one transaction",
	"drizzle":   "outside the Drizzle migrator (for example a separate `psql` step), because it runs every migration in one transaction",
	"typeorm":   "in its own migration class with `transaction = false`, because TypeORM wraps each migration in a transaction",
	"knex":      "in its own migration with `exports.config = { transaction: false }`, because Knex wraps each migration in a transaction",
	"sequelize": "in a raw query outside any `sequelize.transaction(...)`",
	"mikro-orm": "in its own migration class whose `isTransactional()` returns false, because MikroORM wraps each migration in a transaction",
	"sql":       "outside any `BEGIN ... COMMIT` block",
}

var leaveTransactionFix = map[string]string{
	"prisma8":   "Run it outside Prisma 8, which wraps each migration in a transaction. Verify the result and reconcile the migration plan so it does not repeat the operation",
	"prisma":    "Move it to a migration file containing only this statement",
	"drizzle":   "Run it outside the Drizzle migrator, which wraps every migration in a transaction",
	"typeorm":   "Set `transaction = false` on the migration class",
	"knex":      "Add `exports.config = { transaction: false };` to this migration",
	"sequelize": "Run it outside `sequelize.transaction(...)`",
	"mikro-orm": "Override `isTransactional()` to return false on the migration class",
	"sql":       "Move it after `COMMIT`",
}

var lockTakingKinds = map[string]bool{
	"create-index": true, "drop-index": true, "add-column": true, "alter-column-type": true, "set-not-null": true,
	"add-constraint": true, "drop-constraint": true, "rename-constraint": true, "drop-column": true,
	"drop-table": true, "rename-column": true, "rename-table": true, "alter-table-other": true,
	"table-rewrite-command": true, "lock-table-access-exclusive": true, "truncate": true,
}

func frameworkKey(framework string) string {
	if _, ok := nonTransactionalHow[framework]; ok {
		return framework
	}
	return "sql"
}

func whereToRun(operation *migrationOperation, unit *unit) string {
	if operation.inDoBlock {
		if unit.framework == "sql" || operation.ExplicitTransaction {
			return "outside the DO block and any enclosing transaction"
		}
		return "outside the DO block, " + nonTransactionalHow[frameworkKey(unit.framework)]
	}
	if operation.InTransaction {
		return nonTransactionalHow[frameworkKey(unit.framework)]
	}
	return "in this migration, which already runs outside a transaction"
}

// A compact SQL example strips line comments. Give instructions when that would
// lose part of the statement or the index header did not match.
func concurrentIndexSQL(operation *migrationOperation) text {
	if operation.Builder || operation.SQL.kind == nullText || strings.Contains(operation.SQL.value, "--") {
		return nullValue
	}
	fixed := concurrentReplace(createIndexHead, operation.SQL.value)
	if fixed == operation.SQL.value {
		return nullValue
	}
	return someText(fixed)
}

// isDropOfUnknownIndex: DROP INDEX names no table; it is only known when an earlier scanned migration created the
// index.
func isDropOfUnknownIndex(operation *migrationOperation) bool {
	return operation.Kind == "drop-index" && !operation.Table.truthy() && !operation.Concurrent &&
		operation.Index.truthy() && !operation.CreatedInSameUnit && !operation.EmptiedInSameUnit
}

func indexNotConcurrent(operation *migrationOperation, unit *unit, _ *postgresRegistry) *rule.Finding {
	if operation.Kind == "drop-index" {
		return dropIndexNotConcurrent(operation, unit)
	}
	if operation.Kind != "create-index" || operation.Concurrent || operation.OnlyParent {
		return nil
	}
	if !holdsRows(operation) {
		return nil
	}
	table := displayTable(operation, "postgres")
	label := displaySQL(operation.SQL)
	if !operation.Builder {
		label = indexOnClause.Split(label)[0]
	}
	label = "`" + label + "`"
	fixedSQL := concurrentIndexSQL(operation)
	fix := "Add `CONCURRENTLY` immediately after `INDEX`"
	if operation.Builder {
		fix = builderConcurrentFix(unit.framework, operation)
	} else if fixedSQL.truthy() {
		fix = "Use `" + displaySQL(fixedSQL) + "`"
	}
	where := whereToRun(operation, unit)
	after := fix
	if fixedSQL.truthy() {
		after = displaySQL(fixedSQL)
	}
	return createFinding(operation, "migration-index-not-concurrent", findingText{
		message:    label + " on existing table `" + table + "` blocks writes for the whole build. " + fix + " " + where + ". A failed concurrent build leaves an invalid index; drop it and retry.",
		suggestion: fix + " " + where + ".",
		before:     displaySQL(operation.SQL),
		after:      after,
	})
}

func dropIndexNotConcurrent(operation *migrationOperation, unit *unit) *rule.Finding {
	if operation.Concurrent || containsPlaceholder(operation.Index) {
		return nil
	}
	if !isDropOfUnknownIndex(operation) && !holdsRows(operation) {
		return nil
	}
	multiple := len(operation.DropIndexes) > 1
	subject := "its table"
	switch {
	case operation.Table.truthy():
		subject = "existing table `" + displayTable(operation, "postgres") + "`"
	case multiple:
		subject = "the affected tables"
	}
	original := ""
	if operation.SQL.isString() {
		original = replaceWith(trailingSemi, jskit.Trim(operation.SQL.value), "")
	}
	fixedSQL := concurrentDropSQL(operation, original)
	where := whereToRun(operation, unit)
	fix := dropIndexAdvice(operation, unit.framework, fixedSQL, where)
	after := fix
	if fixedSQL.truthy() {
		after = fixedSQL.value
	}
	return createFinding(operation, "migration-index-not-concurrent", findingText{
		message:    "`" + original + "` takes an ACCESS EXCLUSIVE lock on " + subject + ", blocking reads and writes while it waits for running queries and while it drops. " + fix + ". `DROP INDEX CONCURRENTLY` drops one index per statement and does not support `CASCADE`.",
		suggestion: fix + ".",
		before:     original,
		after:      after,
	})
}

func concurrentDropSQL(operation *migrationOperation, sql string) text {
	if operation.Builder || operation.DropCascade || len(operation.DropIndexes) != 1 {
		return nullValue
	}
	fixed := concurrentReplace(dropIndexHead, sql)
	if fixed == sql {
		return nullValue
	}
	return someText(fixed)
}

func dropIndexAdvice(operation *migrationOperation, framework string, fixedSQL text, where string) string {
	if operation.Builder {
		return builderConcurrentDropFix(framework, operation) + " " + where
	}
	if fixedSQL.truthy() {
		return "Use `" + fixedSQL.value + "` " + where
	}
	return "Review the affected indexes and plan the drop in a maintenance window"
}

func builderConcurrentDropFix(framework string, operation *migrationOperation) string {
	if framework == "sequelize" {
		return "Pass `{ concurrently: true }` to `queryInterface.removeIndex('" + operation.Table.String() + "', ...)`"
	}
	return "Use a raw `DROP INDEX CONCURRENTLY ...` query"
}

func builderConcurrentFix(framework string, operation *migrationOperation) string {
	table := displayTable(operation, "postgres")
	if framework == "sequelize" {
		return "Pass `{ concurrently: true }` to `queryInterface.addIndex('" + operation.Table.String() + "', ...)`"
	}
	if framework == "knex" {
		return "Use `knex.raw('CREATE INDEX CONCURRENTLY ... ON " + table + " (...)')`"
	}
	return "Use `queryRunner.query('CREATE INDEX CONCURRENTLY ... ON " + table + " (...)')`"
}

func concurrentCommandLabel(operation *migrationOperation) string {
	switch operation.Kind {
	case "create-index":
		return "CREATE INDEX CONCURRENTLY"
	case "drop-index":
		return "DROP INDEX CONCURRENTLY"
	case "table-rewrite-command":
		return "REINDEX ... CONCURRENTLY"
	case "lock-table-access-exclusive":
		if operation.Command.is("DETACH PARTITION") {
			return "DETACH PARTITION ... CONCURRENTLY"
		}
	}
	return ""
}

func concurrentInTransaction(operation *migrationOperation, unit *unit, _ *postgresRegistry) *rule.Finding {
	if !operation.Concurrent || !operation.InTransaction {
		return nil
	}
	label := concurrentCommandLabel(operation)
	if label == "" {
		return nil
	}
	fix := leaveTransactionFix[frameworkKey(unit.framework)]
	if operation.inDoBlock {
		fix = "Run it " + whereToRun(operation, unit)
	} else if operation.ExplicitTransaction && unit.framework != "sequelize" {
		fix = "Run it outside the explicit transaction callback and any enclosing migration transaction"
	}
	message := "`" + label + "` cannot run inside a transaction block, so this migration fails when it runs. " + fix + "."
	switch operation.Kind {
	case "create-index":
		message += " Each statement then commits on its own, so keep it idempotent (`IF NOT EXISTS`)."
	case "drop-index":
		message += " Use `IF EXISTS` if rerunning the migration should tolerate an already removed index."
	}
	return createFinding(operation, "migration-concurrent-in-transaction", findingText{
		message:    message,
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL) + " -- inside a transaction",
		after:      displaySQL(operation.SQL) + " -- " + jskit.ToLowerCase(fix),
	})
}

var rewriteFix = map[string]string{
	"VACUUM FULL": "Use `pg_repack` to rebuild the table online, or run it in a maintenance window",
	"CLUSTER":     "Use `pg_repack --order-by` to reorder the table online, or run it in a maintenance window",
	"REINDEX":     "Use `REINDEX ... CONCURRENTLY` (PostgreSQL 12+) outside a transaction",
}

func tableRewriteCommand(operation *migrationOperation, _ *unit, _ *postgresRegistry) *rule.Finding {
	if operation.Kind != "table-rewrite-command" || operation.Concurrent {
		return nil
	}
	if operation.Table.truthy() && !holdsRows(operation) {
		return nil
	}
	fix, known := rewriteFix[operation.Command.or("")]
	if !known {
		effect := "can copy or rewrite the table"
		if operation.Command.is("SET EXPRESSION") {
			effect = "recomputes every row for a stored generated column"
		}
		return ddlWarning(operation, "migration-table-rewrite-command",
			"`"+operation.Command.String()+"` on `"+displayTable(operation, "postgres")+"` "+effect+" under an ACCESS EXCLUSIVE lock that blocks reads and writes.",
			"Check the storage change and table size, and schedule the rewrite in a maintenance window.")
	}
	blocked := "reads and writes"
	after := "pg_repack --table " + operation.Table.or("<table>")
	if operation.Command.is("REINDEX") {
		blocked = "writes (and reads that use the index)"
		after = reindexHead.Replace(displaySQL(operation.SQL), func(match *jsre.Match) string {
			return "REINDEX " + match.Groups[1] + " CONCURRENTLY"
		})
	}
	return createFinding(operation, "migration-table-rewrite-command", findingText{
		message:    "`" + displaySQL(operation.SQL) + "` holds a lock that blocks " + blocked + " until it finishes. " + fix + ". Its run time grows with the table size.",
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL),
		after:      after,
	})
}

func lockTimeoutFix(framework string) string {
	switch framework {
	case "typeorm":
		return "Before the affected DDL, run `await queryRunner.query(\"" + lockTimeoutStatement + "\")`"
	case "knex":
		return "Before the affected DDL, run `await knex.raw(\"" + lockTimeoutStatement + "\")`"
	case "mikro-orm":
		return "Before the affected DDL, run `this.addSql(\"" + lockTimeoutStatement + "\")`"
	case "sequelize":
		return "Before the affected DDL, run `await queryInterface.sequelize.query(\"" + lockTimeoutStatement + "\")`"
	}
	return "Before the affected DDL, run `" + lockTimeoutStatement + "`"
}

// missingLockTimeout reports once per file the first statement that queues for a lock on an existing table with no
// lock_timeout set before it.
func missingLockTimeout(operations []*migrationOperation, unit *unit) *rule.Finding {
	operation := firstLockWithoutTimeout(operations)
	if operation == nil {
		return nil
	}
	fix := lockTimeoutFix(unit.framework)
	lockTarget := "its table"
	if operation.Table.truthy() {
		lockTarget = "`" + displayTable(operation, "postgres") + "`"
	}
	return createFinding(operation, "migration-missing-lock-timeout", findingText{
		message:    "`" + displaySQL(operation.SQL) + "` waits for a lock on " + lockTarget + " without a known positive `lock_timeout`, and every later query on that table queues behind the wait. " + fix + " so a blocked DDL fails fast instead of queueing every query behind it, then retry. Verify the effective timeout on the connection that runs the DDL.",
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL),
		after:      lockTimeoutStatement + " " + displaySQL(operation.SQL),
	})
}

var typeNames = map[string]string{
	"int2": "smallint", "int4": "integer", "int8": "bigint", "float4": "real", "float8": "double precision",
	"bool": "boolean", "bpchar": "char", "varbit": "bit varying",
}

// wideningTypes are target types where some source types change without a rewrite (longer varchar, wider numeric).
var wideningTypes = map[string]bool{"varchar": true, "text": true, "numeric": true, "varbit": true}

func typeText(columnType *columnType) string {
	if columnType == nil {
		return "a new type"
	}
	name := columnType.Name.String()
	if columnType.Name.isString() {
		if display, ok := typeNames[columnType.Name.value]; ok {
			name = display
		}
	}
	var modifiers []string
	for _, modifier := range columnType.Modifiers {
		if modifier != nil {
			modifiers = append(modifiers, jsNumber(modifier.value))
		}
	}
	result := name
	if len(modifiers) > 0 {
		result += "(" + strings.Join(modifiers, ",") + ")"
	}
	if columnType.Array {
		result += "[]"
	}
	return result
}

// modifierAt is `modifiers[index] ?? 0`.
func modifierAt(modifiers []*number, index int) float64 {
	if index < len(modifiers) && modifiers[index] != nil {
		return modifiers[index].value
	}
	return 0
}

func sameModifiers(left []*number, right []*number) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if (left[index] == nil) != (right[index] == nil) || (left[index] != nil && left[index].value != right[index].value) {
			return false
		}
	}
	return true
}

var fractionalSecondTypes = map[string]bool{"timestamp": true, "timestamptz": true, "time": true, "timetz": true}

// secondsPrecision is the fractional digits a date or time type keeps; without a modifier it keeps all six.
func secondsPrecision(columnType *columnType) float64 {
	if len(columnType.Modifiers) == 0 {
		return maxSecondsPrecision
	}
	return min(modifierAt(columnType.Modifiers, 0), maxSecondsPrecision)
}

const maxSecondsPrecision = 6

func isSafeTypeChange(previous *columnType, next *columnType) bool {
	if previous.Array != next.Array {
		return false
	}
	if previous.Name == next.Name && sameModifiers(previous.Modifiers, next.Modifiers) {
		return true
	}
	// Any length or element change of an array converts every element, except dropping the length.
	if next.Array {
		return previous.Name == next.Name && len(next.Modifiers) == 0
	}
	if next.Name.is("inet") {
		return previous.Name.is("cidr")
	}
	if next.Name == previous.Name && next.Name.isString() && fractionalSecondTypes[next.Name.value] {
		return secondsPrecision(next) >= secondsPrecision(previous)
	}
	textual := func(name text) bool { return name.is("varchar") || name.is("text") }
	if next.Name.is("text") {
		return textual(previous.Name)
	}
	if next.Name.is("varchar") && textual(previous.Name) {
		if len(next.Modifiers) == 0 {
			return true
		}
		return previous.Name.is("varchar") && len(previous.Modifiers) > 0 &&
			modifierAt(next.Modifiers, 0) >= modifierAt(previous.Modifiers, 0)
	}
	if next.Name == previous.Name && (next.Name.is("numeric") || next.Name.is("varbit")) {
		if len(next.Modifiers) == 0 {
			return true
		}
		if len(previous.Modifiers) == 0 {
			return false
		}
		sameScale := modifierAt(next.Modifiers, 1) == modifierAt(previous.Modifiers, 1)
		return sameScale && modifierAt(next.Modifiers, 0) >= modifierAt(previous.Modifiers, 0)
	}
	return false
}

func columnTypeJSON(columnType *columnType) string {
	if columnType == nil {
		return "null"
	}
	modifiers := make([]any, len(columnType.Modifiers))
	for index, modifier := range columnType.Modifiers {
		if modifier != nil {
			modifiers[index] = modifier.value
		}
	}
	return stringify(rule.NewObject().Set("name", columnType.Name.jsonValue()).Set("modifiers", modifiers).Set("array", columnType.Array))
}

func columnTypeRewrite(operation *migrationOperation, _ *unit, registry *postgresRegistry) *rule.Finding {
	if operation.Kind != "alter-column-type" || !holdsRows(operation) {
		return nil
	}
	if containsPlaceholder(operation.ColumnName) || containsPlaceholder(someText(columnTypeJSON(operation.Type))) {
		return nil
	}
	var previous *columnType
	if identity := postgresTableIdentity(operation.identity()); identity.truthy() {
		previous = registry.columnTypes[identity.value][operation.ColumnName]
	}
	next := operation.Type
	if previous != nil && next != nil && !operation.HasUsing && isSafeTypeChange(previous, next) {
		return nil
	}
	table := displayTable(operation, "postgres")
	column := display(operation.ColumnName, "postgres")
	change := ""
	if previous != nil && next != nil {
		change = " from `" + typeText(previous) + "` to `" + typeText(next) + "`"
	}
	label := "`ALTER COLUMN " + column + " TYPE " + typeText(next) + "`" + change
	if operation.Builder {
		label = "`" + displaySQL(operation.SQL) + "`"
	}
	fix := "Add a new column, dual-write, backfill in batches, switch reads, then drop the old column"
	caveat := ""
	switch {
	case previous == nil && next != nil && next.Name.isString() && wideningTypes[next.Name.value] && !operation.HasUsing:
		caveat = " If `" + operation.ColumnName.String() + "` is currently a shorter `varchar` or a narrower `numeric`, this is metadata-only and safe; mark it reviewed."
	case operation.Builder:
		caveat = " If only nullability or the default changes, use `ALTER COLUMN ... SET/DROP NOT NULL` or `SET DEFAULT` instead, which do not rewrite."
	}
	return createFinding(operation, "migration-column-type-rewrite", findingText{
		message:    label + " rewrites `" + table + "` and rebuilds its indexes under an ACCESS EXCLUSIVE lock, blocking reads and writes until it finishes. " + fix + "." + caveat,
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL),
		after:      "ADD COLUMN " + display(someText(operation.ColumnName.or("column")+"_new"), "postgres") + " " + typeText(next) + "; dual-write; backfill in batches; swap",
	})
}

func setNotNullScan(operation *migrationOperation, _ *unit, registry *postgresRegistry) *rule.Finding {
	namedConstraint := operation.Kind == "add-constraint" && operation.ConstraintType.is("not-null")
	if (operation.Kind != "set-not-null" && !namedConstraint) || operation.NotValid || !holdsRows(operation) {
		return nil
	}
	if containsPlaceholder(operation.ColumnName) || hasValidatedNotNullCheck(registry, operation) {
		return nil
	}
	table := displayTable(operation, "postgres")
	column := display(operation.ColumnName, "postgres")
	if namedConstraint {
		return ddlWarning(operation, "migration-set-not-null-scan",
			"Adding a NOT NULL constraint on `"+table+"."+column+"` scans the table under an ACCESS EXCLUSIVE lock.",
			"Add the constraint with NOT VALID, backfill any NULLs, then run VALIDATE CONSTRAINT in a later migration.")
	}
	constraint := display(someText(operation.Table.String()+"_"+operation.ColumnName.String()+"_not_null"), "postgres")
	steps := "`ALTER TABLE " + table + " ADD CONSTRAINT " + constraint + " CHECK (" + column + " IS NOT NULL) NOT VALID;`, then in a later migration `ALTER TABLE " + table + " VALIDATE CONSTRAINT " + constraint + ";` and `SET NOT NULL`"
	return createFinding(operation, "migration-set-not-null-scan", findingText{
		message:    "`SET NOT NULL` on `" + table + "." + column + "` scans the whole table under an ACCESS EXCLUSIVE lock to prove it has no NULLs. Instead: " + steps + " (PostgreSQL 12+ then skips the scan), and finally drop the check. The column must be backfilled first either way.",
		suggestion: steps + ".",
		before:     displaySQL(operation.SQL),
		after:      "ADD CONSTRAINT " + constraint + " CHECK (" + column + " IS NOT NULL) NOT VALID; -- later: VALIDATE CONSTRAINT " + constraint + "; SET NOT NULL",
	})
}

var constraintLocks = map[string]string{
	"foreign": "a SHARE ROW EXCLUSIVE lock on it and on the referenced table, blocking writes to both",
	"check":   "an ACCESS EXCLUSIVE lock, blocking reads and writes",
}

func constraintLabel(operation *migrationOperation) string {
	if operation.Builder {
		return "`" + displaySQL(operation.SQL) + "`"
	}
	kind := "CHECK"
	if operation.ConstraintType.is("foreign") {
		kind = "FOREIGN KEY"
	}
	name := ""
	if operation.ConstraintName.truthy() {
		name = " " + display(operation.ConstraintName, "postgres")
	}
	return "`ADD CONSTRAINT" + name + " " + kind + "`"
}

func addedWithoutNotValid(operation *migrationOperation) *rule.Finding {
	table := displayTable(operation, "postgres")
	name := display(someText(operation.ConstraintName.or(operation.Table.String()+"_constraint")), "postgres")
	inline := operation.Kind == "add-column"
	locks, known := constraintLocks[operation.ConstraintType.or("")]
	if !known {
		locks = "undefined"
	}
	if inline && operation.ConstraintType.is("foreign") {
		locks = "an ACCESS EXCLUSIVE lock on it (from `ADD COLUMN`) and a SHARE ROW EXCLUSIVE lock on the referenced table"
	}
	var fix string
	switch {
	case inline:
		fix = "Drop the inline constraint from `ADD COLUMN`, add it with `ALTER TABLE " + table + " ADD CONSTRAINT " + name + " ... NOT VALID;` (a column definition cannot carry `NOT VALID`), then run `ALTER TABLE " + table + " VALIDATE CONSTRAINT " + name + ";` in a later migration"
	case operation.Builder:
		fix = "Add it with a raw query ending in `NOT VALID`, then run `ALTER TABLE " + table + " VALIDATE CONSTRAINT " + name + ";` in a later migration"
	default:
		fix = "Add `NOT VALID`, then run `ALTER TABLE " + table + " VALIDATE CONSTRAINT " + name + ";` in a later migration"
	}
	after := displaySQL(operation.SQL) + " NOT VALID; -- later: ALTER TABLE " + table + " VALIDATE CONSTRAINT " + name
	if operation.Builder || inline {
		after = "ALTER TABLE " + table + " ADD CONSTRAINT " + name + " ... NOT VALID; -- later: VALIDATE CONSTRAINT " + name
	}
	return createFinding(operation, "migration-constraint-not-valid", findingText{
		message:    constraintLabel(operation) + " on existing table `" + table + "` checks every row while holding " + locks + ". " + fix + "; validation takes a lock that allows reads and writes. New and updated rows are checked as soon as the `NOT VALID` constraint exists.",
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL),
		after:      after,
	})
}

type addedMatch uint8

const (
	notAdded addedMatch = iota
	addedHere
	possibleAlias
)

func wasAddedInCurrentTransaction(operation *migrationOperation, unit *unit) addedMatch {
	if containsPlaceholder(operation.Table) || containsPlaceholder(operation.ConstraintName) {
		return notAdded
	}
	for _, entry := range defaultHistory(operation, unit) {
		earlier := entry.earlier
		if earlier.ConstraintName != operation.ConstraintName {
			continue
		}
		switch earlier.Kind {
		case "add-constraint":
			switch {
			case !earlier.NotValid:
				return notAdded
			case entry.matchesAlias:
				return possibleAlias
			}
			return addedHere
		case "drop-constraint", "rename-constraint":
			return notAdded
		}
	}
	return notAdded
}

func validatedInSameTransaction(operation *migrationOperation, unit *unit) *rule.Finding {
	if !operation.InTransaction || !operation.ConstraintName.truthy() {
		return nil
	}
	match := wasAddedInCurrentTransaction(operation, unit)
	if match == notAdded {
		return nil
	}
	name := display(operation.ConstraintName, "postgres")
	ambiguous := match == possibleAlias
	message := "`VALIDATE CONSTRAINT " + name + "` runs in the same transaction as its `NOT VALID` add, so the add's lock is held for the whole validation scan and `NOT VALID` gains nothing. Move `VALIDATE CONSTRAINT " + name + "` to a later migration (or commit between the two). The constraint already applies to new rows after the add."
	if ambiguous {
		message = "`VALIDATE CONSTRAINT " + name + "` may validate a constraint added in the same transaction. If both references resolve to the same table, the add's lock is held through validation."
	}
	finding := createFinding(operation, "migration-constraint-not-valid", findingText{
		message:    message,
		suggestion: "Move `VALIDATE CONSTRAINT " + name + "` to a later migration.",
		before:     "ADD CONSTRAINT " + name + " ... NOT VALID; VALIDATE CONSTRAINT " + name + "; -- one transaction",
		after:      "ADD CONSTRAINT " + name + " ... NOT VALID; -- next migration: VALIDATE CONSTRAINT " + name,
	})
	if ambiguous {
		finding.Set("contextualReason", "The search path determines whether these qualified and unqualified references name the same table.")
	}
	return finding
}

func hasNonNullDefaultOrComputed(operation *migrationOperation) bool {
	if operation.Identity || operation.GeneratedStored || operation.generatedVirtual {
		return true
	}
	if !operation.HasDefault {
		return false
	}
	return operation.DefaultExpression == nil || !operation.DefaultExpression.nullConstant
}

func constraintNotValid(operation *migrationOperation, unit *unit, _ *postgresRegistry) *rule.Finding {
	if operation.Kind == "validate-constraint" {
		return validatedInSameTransaction(operation, unit)
	}
	if operation.Kind == "add-column" && holdsRows(operation) && len(operation.InlineConstraints) > 0 {
		for _, inline := range operation.InlineConstraints {
			if inline.NotValid {
				continue
			}
			if inline.ConstraintType == "foreign" && !hasNonNullDefaultOrComputed(operation) {
				continue
			}
			if _, locks := constraintLocks[inline.ConstraintType]; locks {
				copied := *operation
				copied.ConstraintType = someText(inline.ConstraintType)
				copied.ConstraintName = inline.ConstraintName
				return addedWithoutNotValid(&copied)
			}
		}
		return nil
	}
	if operation.Kind != "add-constraint" || operation.NotValid || !holdsRows(operation) {
		return nil
	}
	if _, locks := constraintLocks[operation.ConstraintType.or("")]; !locks {
		return nil
	}
	return addedWithoutNotValid(operation)
}

func constraintWithoutIndex(operation *migrationOperation, _ *unit, _ *postgresRegistry) *rule.Finding {
	if !holdsRows(operation) {
		return nil
	}
	if operation.Kind == "add-column" {
		var key *inlineConstraint
		for index := range operation.InlineConstraints {
			if kind := operation.InlineConstraints[index].ConstraintType; kind == "primary" || kind == "unique" {
				key = &operation.InlineConstraints[index]
				break
			}
		}
		if key == nil {
			return nil
		}
		kind := "UNIQUE"
		if key.ConstraintType == "primary" {
			kind = "PRIMARY KEY"
		}
		table := displayTable(operation, "postgres")
		suggestion := "Add the column without " + kind + ". In a separate migration outside a transaction, use CREATE UNIQUE INDEX CONCURRENTLY with the same uniqueness options, then attach it with ADD CONSTRAINT ... " + kind + " USING INDEX where supported."
		return createFinding(operation, "migration-constraint-without-index", findingText{
			message:    "`ADD COLUMN ... " + kind + "` on existing table `" + table + "` builds an index and blocks reads and writes for the whole build.",
			suggestion: suggestion,
			before:     displaySQL(operation.SQL),
			after:      "-- " + suggestion,
		})
	}
	if operation.Kind != "add-constraint" || operation.UsingIndex {
		return nil
	}
	if operation.ConstraintType.is("exclusion") {
		return ddlWarning(operation, "migration-constraint-without-index",
			"Adding an EXCLUDE constraint on `"+displayTable(operation, "postgres")+"` builds an index while blocking reads and writes.",
			"Schedule the build in a maintenance window. EXCLUDE cannot attach a prebuilt index with USING INDEX.")
	}
	if !operation.ConstraintType.is("unique") && !operation.ConstraintType.is("primary") {
		return nil
	}
	table := displayTable(operation, "postgres")
	kind, suffix := "UNIQUE", "key"
	caveat := " A duplicate makes the concurrent build fail and leaves an invalid index to drop."
	if operation.ConstraintType.is("primary") {
		kind, suffix = "PRIMARY KEY", "pkey"
		caveat = " A primary key also needs NOT NULL columns; prove them first with a validated `CHECK (... IS NOT NULL)`."
	}
	index := display(someText(operation.ConstraintName.or(operation.Table.String()+"_"+suffix)), "postgres")
	unique := "`CREATE UNIQUE INDEX CONCURRENTLY " + index + " ON " + table + " (...);`"
	attach := "`ALTER TABLE " + table + " ADD CONSTRAINT " + index + " " + kind + " USING INDEX " + index + ";`"
	return createFinding(operation, "migration-constraint-without-index", findingText{
		message:    "`ADD " + kind + "` on existing table `" + table + "` builds its index while blocking reads and writes for the whole build. Build the index first with " + unique + " (outside a transaction), then " + attach + ", which only takes a brief lock." + caveat,
		suggestion: unique + " then " + attach,
		before:     displaySQL(operation.SQL),
		after:      "CREATE UNIQUE INDEX CONCURRENTLY " + index + " ON " + table + " (...); ALTER TABLE " + table + " ADD CONSTRAINT " + index + " " + kind + " USING INDEX " + index,
	})
}

func dropTarget(operation *migrationOperation, dialect string) (label string, subject string) {
	table := displayTable(operation, dialect)
	if operation.Kind == "drop-table" {
		return "DROP TABLE " + table, "`" + table + "`"
	}
	column := display(operation.ColumnName, dialect)
	return "DROP COLUMN " + column, "`" + table + "." + column + "`"
}

// isScript says the unit is SQL that runs from start to end: a rollback in a code migration may be conditional or on
// another connection.
func (u *unit) isScript() bool {
	switch u.framework {
	case "sql", "drizzle", "prisma", "prisma8":
		return true
	}
	return false
}

func breakingDrop(operation *migrationOperation, unit *unit, _ *postgresRegistry) *rule.Finding {
	if operation.Kind == "drop-schema-cascade" {
		return ddlWarning(operation, "migration-breaking-drop",
			"DROP SCHEMA CASCADE removes all objects in the schema and can remove dependent objects in other schemas.",
			"Review dependencies, retire app usage and verify backups before dropping the schema.")
	}
	if operation.Kind == "drop-database" {
		return ddlWarning(operation, "migration-breaking-drop",
			"DROP DATABASE removes the whole database, with every table and all of its data.",
			"Verify that nothing uses the database any more and that its backups restore before dropping it.")
	}
	if operation.Kind == "truncate" && unit.dialect == "mysql" && holdsRows(operation) {
		return ddlWarning(operation, "migration-breaking-drop",
			"TRUNCATE removes all rows from `"+displayTable(operation, "mysql")+"` and commits at once, so MySQL cannot roll it back.",
			"Verify that all rows are disposable before truncating.")
	}
	if operation.Kind == "truncate" && unit.dialect == "postgres" && holdsRows(operation) {
		if operation.truncateRolledBack && unit.isScript() {
			return nil
		}
		return ddlWarning(operation, "migration-breaking-drop",
			"TRUNCATE removes all rows from `"+displayTable(operation, "postgres")+"` and blocks reads and writes until commit.",
			"Verify that all rows are disposable and check dependent tables before truncating.")
	}
	if (operation.Kind != "drop-column" && operation.Kind != "drop-table") || !isExistingTable(operation, operation.CreatedInSameUnit) {
		return nil
	}
	if operation.renamedInSameUnit {
		return nil
	}
	label, subject := dropTarget(operation, unit.dialect)
	return droppedInUse(operation, label, subject)
}

func droppedInUse(operation *migrationOperation, label string, subject string) *rule.Finding {
	fix := "Remove all reads and writes (and the ORM field), deploy, then drop it in a later release"
	return createFinding(operation, "migration-breaking-drop", findingText{
		message:    "`" + label + "` breaks app versions still running during the deploy, because they still read or write " + subject + ". " + fix + ". If no deployed version uses it any more, mark it reviewed.",
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL) + " -- same release as the code change",
		after:      "release N: stop using " + strings.ReplaceAll(subject, "`", "") + "; release N+1: " + label,
	})
}

func breakingRename(operation *migrationOperation, unit *unit, _ *postgresRegistry) *rule.Finding {
	if (operation.Kind != "rename-column" && operation.Kind != "rename-table") || !isExistingTable(operation, operation.CreatedInSameUnit) {
		return nil
	}
	if operation.nameRecreatedInSameUnit {
		return nil
	}
	dialect := unit.dialect
	table := displayTable(operation, dialect)
	isColumn := operation.Kind == "rename-column"
	from := table
	if isColumn {
		from = display(operation.ColumnName, dialect)
	}
	to := display(operation.NewName, dialect)
	fix := "Create " + to + " (or a view named " + from + " over it), switch reads and writes, then drop " + from + " in a later release"
	renamed := table
	if isColumn {
		fix = "Add " + to + ", dual-write both columns, switch reads to " + to + ", then drop " + from + " in a later release"
		renamed = "COLUMN " + from
	}
	return createFinding(operation, "migration-breaking-rename", findingText{
		message:    "`RENAME " + renamed + " TO " + to + "` breaks app versions still running during the deploy, because they still use `" + from + "`. " + fix + ". If every running version already uses the new name, mark it reviewed.",
		suggestion: fix + ".",
		before:     displaySQL(operation.SQL),
		after:      strings.SplitN(fix, ",", 2)[0] + "; ...",
	})
}

func accessExclusiveLock(operation *migrationOperation, unit *unit, _ *postgresRegistry) *rule.Finding {
	if operation.Kind != "lock-table-access-exclusive" || operation.Concurrent || !isExistingTable(operation, false) {
		return nil
	}
	if operation.Command.truthy() {
		if operation.CreatedInSameUnit {
			return nil
		}
		suggestion := "Consider DETACH PARTITION CONCURRENTLY outside a transaction when the partition layout permits it."
		if operation.Command.is("REFRESH MATERIALIZED VIEW") {
			suggestion = "Consider REFRESH MATERIALIZED VIEW CONCURRENTLY if the view is populated and has a suitable unique index."
		}
		return ddlWarning(operation, "migration-table-access-exclusive-lock",
			"`"+operation.Command.String()+"` without CONCURRENTLY takes an ACCESS EXCLUSIVE lock on `"+displayTable(operation, "postgres")+"` and blocks readers until commit.", suggestion)
	}
	mayReachExistingDescendants := false
	for _, entry := range defaultHistory(operation, unit) {
		if entry.reachesDescendant && !attachedSubtreeWasCreatedInTransaction(entry.earlier, operation, unit) {
			mayReachExistingDescendants = true
			break
		}
		if entry.earlier.Kind == "create-table" && !entry.earlier.CreateIfAbsent {
			return nil
		}
	}
	suggestion := "Check whether a weaker lock protects the migration, or keep the locking transaction short."
	table := displayTable(operation, "postgres")
	lockTarget := "existing table `" + table + "`"
	if mayReachExistingDescendants {
		lockTarget = "table `" + table + "` and its descendants"
	}
	return createFinding(operation, "migration-table-access-exclusive-lock", findingText{
		message:    "Locking " + lockTarget + " in ACCESS EXCLUSIVE mode blocks reads and writes until the transaction releases the lock. " + suggestion,
		suggestion: suggestion,
		before:     displaySQL(operation.SQL),
		after:      "Review the lock mode and the work performed before COMMIT.",
	})
}

func ddlWarning(operation *migrationOperation, id, message, suggestion string) *rule.Finding {
	return createFinding(operation, id, findingText{
		message: message, suggestion: suggestion,
		before: displaySQL(operation.SQL), after: "-- " + suggestion,
	})
}

func unparsedStatement(operation *migrationOperation, _ *unit, _ *postgresRegistry) *rule.Finding {
	if operation.Kind == "unparsed" && operation.Command.is("DO") {
		return ddlWarning(operation, "migration-unparsed",
			"The DO block contains procedural SQL that the migration checker could not analyze.",
			"Review the block manually for locking, table rewrites and destructive operations.")
	}
	if operation.Kind != "unparsed" || operation.ParseError == nil {
		return nil
	}
	line := jsNumber(operation.ParseError.Line)
	finding := createFinding(operation, "migration-unparsed", findingText{
		message:    "The PostgreSQL parser rejected this statement (`" + operation.ParseError.Message + "` at line " + line + "), so no migration rule checked it. Fix the SQL, or review it by hand if it uses grammar from a newer server or an extension.",
		suggestion: "Check the SQL at line " + line + ".",
		before:     displaySQL(operation.SQL),
		after:      "SQL that PostgreSQL 18 parses",
	})
	if operation.Dynamic {
		finding.Set("contextualReason", "Statement contains interpolated values the parser cannot see.")
	}
	return finding
}

func notNullWithoutDefaultRule(operation *migrationOperation, unit *unit, registry *postgresRegistry) *rule.Finding {
	// Without a DEFAULT of its own, the column takes the one of its domain.
	if domain := registry.domainOf(operation.Type); domain != nil && domain.hasDefault && !operation.HasDefault {
		return nil
	}
	return notNullWithoutDefault(operation, unit)
}

var operationRules = []operationRule{
	breakingDrop,
	breakingRename,
	unparsedStatement,
	indexNotConcurrent,
	concurrentInTransaction,
	tableRewriteCommand,
	accessExclusiveLock,
	notNullWithoutDefaultRule,
	volatileDefault,
	columnTypeRewrite,
	setNotNullScan,
	constraintNotValid,
	domainColumn,
	constraintWithoutIndex,
}

const interpolatedTableReason = "The table name is interpolated, so the checker cannot tell which table this runs on or whether it already holds rows."

func runRules(operation *migrationOperation, unit *unit, registry *postgresRegistry) []*rule.Finding {
	var findings []*rule.Finding
	for _, check := range operationRules {
		if finding := check(operation, unit, registry); finding != nil {
			findings = append(findings, finding)
		}
	}
	return findings
}

// operationFindings checks a statement on an interpolated table name as if the table existed, and reports it as
// contextual.
func operationFindings(operation *migrationOperation, unit *unit, registry *postgresRegistry) []*rule.Finding {
	if !containsPlaceholder(operation.Table) || (operation.CreatedInSameUnit && operation.Kind != "lock-table-access-exclusive") {
		return runRules(operation, unit, registry)
	}
	operation.assumeTableExists = true
	findings := runRules(operation, unit, registry)
	operation.assumeTableExists = false
	for _, finding := range findings {
		if _, ok := finding.Get("contextualReason"); !ok {
			finding.Set("contextualReason", interpolatedTableReason)
		}
	}
	return findings
}

// checkPostgresUnit runs the rules over a unit whose operations annotateUnit already annotated.
func checkPostgresUnit(unit *unit, registry *postgresRegistry) []*rule.Finding {
	findings := []*rule.Finding{}
	for _, operation := range unit.operations {
		resolveDroppedIndexTable(operation, unit, registry)
		findings = append(findings, operationFindings(operation, unit, registry)...)
		recordOperation(registry, operation)
	}
	if lockTimeout := missingLockTimeout(unit.operations, unit); lockTimeout != nil {
		findings = append(findings, lockTimeout)
	}
	return sortFindings(findings)
}
