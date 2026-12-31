package migrations

import "strings"

// keySet is a Set<string | null> of table keys.
type keySet map[text]bool

func (s keySet) clone() keySet {
	copied := make(keySet, len(s))
	for key := range s {
		copied[key] = true
	}
	return copied
}

// remove is Set.delete, reporting whether the key was there.
func (s keySet) remove(key text) bool {
	if !s[key] {
		return false
	}
	delete(s, key)
	return true
}

type tableTracking struct {
	createdTables          keySet
	temporaryTables        keySet
	droppedExistingTables  keySet
	unknownTemporaryTables bool
}

func newTableTracking() *tableTracking {
	return &tableTracking{createdTables: keySet{}, temporaryTables: keySet{}, droppedExistingTables: keySet{}}
}

func (t *tableTracking) snapshot() *tableTracking {
	return &tableTracking{
		createdTables:          t.createdTables.clone(),
		temporaryTables:        t.temporaryTables.clone(),
		droppedExistingTables:  t.droppedExistingTables.clone(),
		unknownTemporaryTables: t.unknownTemporaryTables,
	}
}

type sqliteSavepoint struct {
	name   text
	tables *tableTracking
}

type emptiedSavepoint struct {
	name          text
	emptied       keySet
	truncateCount int
}

// Keep the statements as well as the table set. A rollback undoes the
// destructive effect of these statements, but they still acquired locks.
type pendingTruncates []*migrationOperation

func (pending *pendingTruncates) rollbackTo(count int) {
	for _, operation := range (*pending)[count:] {
		operation.truncateRolledBack = true
	}
	*pending = (*pending)[:count]
}

func tableSchemaForOperation(kind string, table text, schema text, dialect string, state *tableTracking) text {
	if dialect != "sqlite" || schema.kind != undefinedText {
		return schema
	}
	// SQLite looks in temp first for unqualified references. An unqualified CREATE targets main.
	if kind == "create-table" {
		return someText("main")
	}
	if state.temporaryTables[tableKey(table, dialect, someText("temp"))] {
		return someText("temp")
	}
	if state.unknownTemporaryTables {
		return text{}
	}
	return someText("main")
}

// operationTable is the table one operation names, as its keys and the schema they were built with.
type operationTable struct{ key, schema, renamedKey text }

func annotateSqliteTableKeys(operation *migrationOperation, dialect string, table operationTable, state *tableTracking) {
	if dialect != "sqlite" || table.schema.kind == undefinedText || !table.key.truthy() {
		return
	}
	keys := &sqliteTableKeys{table: table.key, renamedTo: table.renamedKey}
	if copy := operation.SqliteCopyFrom; copy != nil {
		if copySchema := tableSchemaForOperation("data", copy.Table, copy.TableSchema, "sqlite", state); copySchema.kind != undefinedText {
			keys.copyFrom = tableKey(copy.Table, "sqlite", copySchema)
		}
	}
	operation.sqliteTableKeys = keys
}

func forgetSqliteTableTracking(state *tableTracking) {
	clear(state.createdTables)
	clear(state.temporaryTables)
	state.unknownTemporaryTables = true
}

func lastSavepoint[T any](savepoints []T, name text, nameOf func(T) text) int {
	for index := len(savepoints) - 1; index >= 0; index-- {
		if nameOf(savepoints[index]) == name {
			return index
		}
	}
	return -1
}

// hasTransactionalDDL: a rollback also undoes the tables created since. MySQL commits at every DDL statement, and the SQL
// Server rules track creation themselves.
func hasTransactionalDDL(dialect string) bool {
	return dialect == "sqlite" || dialect == "postgres"
}

func applySavepoint(dialect string, operation *migrationOperation, state *tableTracking, savepoints *[]sqliteSavepoint) *tableTracking {
	if !hasTransactionalDDL(dialect) {
		return state
	}
	if operation.Kind == "transaction-end" {
		var start *sqliteSavepoint
		if len(*savepoints) > 0 {
			start = &(*savepoints)[0]
		}
		*savepoints = (*savepoints)[:0]
		if operation.TransactionRollback && start != nil {
			return start.tables.snapshot()
		}
		return state
	}
	if operation.SavepointAction.is("create") {
		*savepoints = append(*savepoints, sqliteSavepoint{name: operation.SavepointName, tables: state.snapshot()})
		return state
	}
	if operation.SavepointAction.truthy() {
		index := lastSavepoint(*savepoints, operation.SavepointName, func(s sqliteSavepoint) text { return s.name })
		if index != -1 {
			tables := (*savepoints)[index].tables
			if operation.SavepointAction.is("rollback") {
				*savepoints = (*savepoints)[:index+1]
				return tables.snapshot()
			}
			*savepoints = (*savepoints)[:index]
			return state
		}
	}
	if dialect == "sqlite" && operation.Kind == "unparsed" {
		forgetSqliteTableTracking(state)
		*savepoints = (*savepoints)[:0]
	}
	return state
}

func trackSqliteTable(dialect string, operation *migrationOperation, key text, renamedKey text, state *tableTracking) {
	if dialect != "sqlite" {
		return
	}
	if operation.Kind == "drop-table" {
		if key.truthy() && !operation.CreatedInSameUnit {
			state.droppedExistingTables[key] = true
		}
		delete(state.createdTables, key)
		delete(state.temporaryTables, key)
	}
	// IF NOT EXISTS establishes that a temporary table is present, but it might predate this unit.
	if operation.Kind == "create-table" && key.truthy() && key == tableKey(operation.Table, "sqlite", someText("temp")) {
		state.temporaryTables[key] = true
	}
	if renamedKey.truthy() && state.temporaryTables.remove(key) {
		state.temporaryTables[renamedKey] = true
	}
	// A replacement restored to an existing name inherits the original table's callers.
	if renamedKey.truthy() && state.droppedExistingTables[renamedKey] {
		delete(state.createdTables, renamedKey)
	}
}

// annotateUnit fills the per-unit context the rules rely on: transaction state and tables created or emptied
// earlier in the unit.
func annotateUnit(operations []*migrationOperation, inTransaction bool, dialect string) {
	tracking := newTableTracking()
	emptiedTables := keySet{}
	renamedIntoTables := keySet{}
	// transactionStart is what a ROLLBACK restores.
	type unitTables struct {
		tables  *tableTracking
		renamed keySet
	}
	var transactionStart *unitTables
	if inTransaction && hasTransactionalDDL(dialect) {
		transactionStart = &unitTables{tables: newTableTracking(), renamed: keySet{}}
	}
	var savepoints []emptiedSavepoint
	var truncates pendingTruncates
	wrapperActive := inTransaction
	var sqliteSavepoints []sqliteSavepoint
	explicitTransaction := false
	for _, operation := range operations {
		tracking = applySavepoint(dialect, operation, tracking, &sqliteSavepoints)
		if operation.Kind == "transaction-begin" {
			if hasTransactionalDDL(dialect) && !explicitTransaction && transactionStart == nil {
				transactionStart = &unitTables{tables: tracking.snapshot(), renamed: renamedIntoTables.clone()}
			}
			explicitTransaction = true
		} else if operation.Kind == "transaction-end" {
			// A later ROLLBACK cannot reach across an explicit COMMIT, even
			// when the migration framework opened the original transaction.
			wrapperActive = false
			if operation.TransactionRollback {
				truncates.rollbackTo(0)
			}
			truncates = truncates[:0]
			if operation.TransactionRollback && transactionStart != nil {
				tracking = transactionStart.tables
				renamedIntoTables = transactionStart.renamed
			}
			transactionStart = nil
			explicitTransaction = operation.TransactionChain
			// AND CHAIN opens the next transaction at once, so its own ROLLBACK returns to here.
			if explicitTransaction && hasTransactionalDDL(dialect) {
				transactionStart = &unitTables{tables: tracking.snapshot(), renamed: renamedIntoTables.clone()}
			}
			clear(emptiedTables)
			savepoints = savepoints[:0]
		}
		applyEmptiedSavepoint(operation, &savepoints, emptiedTables, &truncates)
		operation.InTransaction = inTransaction || explicitTransaction || operation.ExplicitTransaction || operation.inDoBlock
		createdTables := tracking.createdTables
		if operation.ChangesSearchPath {
			forgetUnqualifiedTables(createdTables, emptiedTables, renamedIntoTables)
		}
		schema := tableSchemaForOperation(operation.Kind, operation.Table, operation.TableSchema, dialect, tracking)
		key := tableKey(operation.Table, dialect, schema)
		renamedKey := nullValue
		if operation.Kind == "rename-table" {
			renamedSchema := schema
			if operation.mysqlNewSchema.isString() {
				renamedSchema = operation.mysqlNewSchema
			}
			renamedKey = tableKey(operation.NewName, dialect, renamedSchema)
		}
		annotateSqliteTableKeys(operation, dialect, operationTable{key, schema, renamedKey}, tracking)
		if operation.Kind == "create-table" && key.truthy() && !operation.CreateIfAbsent && !tracking.droppedExistingTables[key] {
			createdTables[key] = true
		}
		operation.CreatedInSameUnit = createdTables[key]
		operation.EmptiedInSameUnit = !key.nullish() && emptiedTables[key]
		if operation.Kind == "drop-index" {
			operation.emptiedTables = emptiedTables.clone()
		}
		// A name that only exists because this unit renamed a table into it is unknown to running app versions.
		operation.renamedInSameUnit = !key.nullish() && renamedIntoTables[key]
		if renamedKey.truthy() {
			if createdTables.remove(key) {
				createdTables[renamedKey] = true
			}
			if emptiedTables.remove(key) {
				emptiedTables[renamedKey] = true
			}
			renamedIntoTables[renamedKey] = true
			delete(renamedIntoTables, key)
		}
		trackSqliteTable(dialect, operation, key, renamedKey, tracking)
		// Inside a transaction the TRUNCATE lock is held, so the table stays empty for the rest of the unit.
		if operation.Kind == "truncate" && key.truthy() && operation.InTransaction {
			emptiedTables[key] = true
			if dialect == "postgres" && (wrapperActive || explicitTransaction) {
				truncates = append(truncates, operation)
			}
		}
	}
	for position, operation := range operations {
		if operation.Kind == "rename-table" {
			operation.nameRecreatedInSameUnit = isRecreatedInSameTransaction(operations, position, dialect)
		}
	}
}

// applyEmptiedSavepoint: rolling back to a savepoint brings back the rows of tables emptied after it. An unknown
// savepoint proves nothing.
func applyEmptiedSavepoint(operation *migrationOperation, savepoints *[]emptiedSavepoint, emptiedTables keySet, truncates *pendingTruncates) {
	if !operation.SavepointAction.truthy() {
		return
	}
	if operation.SavepointAction.is("create") {
		*savepoints = append(*savepoints, emptiedSavepoint{
			name: operation.SavepointName, emptied: emptiedTables.clone(), truncateCount: len(*truncates),
		})
		return
	}
	position := lastSavepoint(*savepoints, operation.SavepointName, func(s emptiedSavepoint) text { return s.name })
	if operation.SavepointAction.is("rollback") {
		clear(emptiedTables)
		if position >= 0 {
			truncates.rollbackTo((*savepoints)[position].truncateCount)
			for key := range (*savepoints)[position].emptied {
				emptiedTables[key] = true
			}
		}
		*savepoints = (*savepoints)[:position+1]
	} else if position != -1 {
		*savepoints = (*savepoints)[:position]
	}
}

func forgetUnqualifiedTables(sets ...keySet) {
	for _, names := range sets {
		for key := range names {
			if key.isString() && strings.HasPrefix(key.value, "[null,") {
				delete(names, key)
			}
		}
	}
}

// isRecreatedInSameTransaction is rename-and-recreate in one transaction: readers never see the old name disappear.
func isRecreatedInSameTransaction(operations []*migrationOperation, position int, dialect string) bool {
	renamed := operations[position]
	if !renamed.InTransaction {
		return false
	}
	key := tableKey(renamed.Table, dialect, renamed.TableSchema)
	for _, later := range operations[position+1:] {
		if later.Kind == "transaction-end" || !later.InTransaction {
			return false
		}
		if later.ChangesSearchPath && !renamed.TableSchema.truthy() {
			return false
		}
		if later.Kind == "create-table" && !later.CreateIfAbsent && tableKey(later.Table, dialect, later.TableSchema) == key {
			return true
		}
	}
	return false
}
