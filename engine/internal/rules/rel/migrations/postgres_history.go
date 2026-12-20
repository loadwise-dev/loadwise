package migrations

import (
	"encoding/json"
	"slices"
)

func transactionConnection(operation *migrationOperation) number {
	return operation.TransactionConnectionScope.or(operation.TransactionScope)
}

func precedingTransactionOperations(operation *migrationOperation, unit *unit) []*migrationOperation {
	connection := transactionConnection(operation)
	preceding := unit.operations[:operation.position]
	sameConnection := preceding
	if connection.set {
		sameConnection = nil
		for _, earlier := range preceding {
			if transactionConnection(earlier).same(connection) {
				sameConnection = append(sameConnection, earlier)
			}
		}
	}
	boundary := -1
	for index := len(sameConnection) - 1; index >= 0; index-- {
		earlier := sameConnection[index]
		if !earlier.InTransaction || !transactionConnection(earlier).same(connection) ||
			earlier.Kind == "transaction-begin" || earlier.Kind == "transaction-end" {
			boundary = index
			break
		}
	}
	return sameConnection[boundary+1:]
}

// isPossibleTableAlias: a qualified and an unqualified reference to the same name may be one table.
func isPossibleTableAlias(identity tableIdentity, key string) bool {
	var parts []*string
	if err := json.Unmarshal([]byte(key), &parts); err != nil || len(parts) < 2 || parts[1] == nil {
		return false
	}
	return identity.Table.is(*parts[1]) && (parts[0] == nil) != (identity.TableSchema.kind == undefinedText)
}

func changesPossibleTableAlias(earlier *migrationOperation, key string) bool {
	if earlier.Kind == "rename-table" {
		renamed := tableIdentity{Table: earlier.NewName, TableSchema: earlier.TableSchema}
		if renamed.Table.nullish() {
			renamed.Table = nullValue
		}
		if isPossibleTableAlias(renamed, key) {
			return true
		}
	}
	if earlier.Kind != "drop-table" && earlier.Kind != "rename-table" && earlier.Kind != "create-table" {
		return false
	}
	return isPossibleTableAlias(earlier.identity(), key)
}

func attachmentParent(operation *migrationOperation) *tableIdentity {
	if operation.Subtype.is("AT_AttachPartition") {
		identity := operation.identity()
		return &identity
	}
	return operation.PostgresInheritanceParent
}

func attachesDescendant(earlier *migrationOperation, key string) bool {
	parent := attachmentParent(earlier)
	return parent != nil && (postgresTableIdentity(*parent) == someText(key) || isPossibleTableAlias(*parent, key))
}

func changesEvidence(earlier *migrationOperation, operation *migrationOperation, reachesDescendant bool) bool {
	switch earlier.Kind {
	case "drop-table", "rename-table", "create-table":
		return true
	}
	return reachesDescendant || earlier.PostgresNewSchema.truthy() ||
		(operation.ConstraintName.truthy() && earlier.ConstraintName == operation.ConstraintName)
}

func changesSchemaIdentity(earlier *migrationOperation, key string) bool {
	if !earlier.PostgresNewSchema.truthy() {
		return false
	}
	target := tableIdentity{Table: earlier.Table, TableSchema: earlier.PostgresNewSchema}
	return isPossibleTableAlias(earlier.identity(), key) || isPossibleTableAlias(target, key)
}

func changedTableIdentity(operation *migrationOperation) text {
	if operation.PostgresNewSchema.truthy() {
		return postgresTableIdentity(tableIdentity{Table: operation.Table, TableSchema: operation.PostgresNewSchema})
	}
	if operation.Kind == "rename-table" {
		return tableKey(operation.NewName, "postgres", operation.TableSchema)
	}
	return nullValue
}

func matchesConstraintAlias(earlier *migrationOperation, operation *migrationOperation, key string) bool {
	return operation.Kind == "validate-constraint" && earlier.ConstraintName == operation.ConstraintName &&
		isPossibleTableAlias(earlier.identity(), key)
}

func inActiveScope(earlier *migrationOperation, operation *migrationOperation) bool {
	scope := earlier.TransactionScope
	return !scope.set || scope.same(operation.TransactionScope) || scope.same(transactionConnection(operation)) ||
		slices.Contains(operation.TransactionAncestorScopes, scope.value)
}

type historyEntry struct {
	earlier           *migrationOperation
	reachesDescendant bool
	matchesAlias      bool
}

// tableHistoryInCurrentTransaction lists, newest first, the earlier operations of the current transaction on the
// table, stopping where the table's identity can no longer be followed. The TypeScript generator has no side effects,
// so the whole list is built at once.
func tableHistoryInCurrentTransaction(operation *migrationOperation, unit *unit, table tableIdentity, trackDescendants bool) []historyEntry {
	identity := postgresTableIdentity(table)
	if !operation.InTransaction || !identity.truthy() {
		return nil
	}
	var history []historyEntry
	currentTransaction := precedingTransactionOperations(operation, unit)
	hasSavepointRollback := false
	for _, earlier := range currentTransaction {
		hasSavepointRollback = hasSavepointRollback || earlier.SavepointAction.is("rollback")
	}
	for index := len(currentTransaction) - 1; index >= 0; index-- {
		earlier := currentTransaction[index]
		changesTableLookup := earlier.ChangesSearchPath && !table.TableSchema.truthy()
		earlierTable := postgresTableIdentity(earlier.identity())
		changedIdentity := changedTableIdentity(earlier)
		changesAlias := changesPossibleTableAlias(earlier, identity.value) || changesSchemaIdentity(earlier, identity.value)
		matchesAlias := matchesConstraintAlias(earlier, operation, identity.value)
		reachesDescendant := trackDescendants && attachesDescendant(earlier, identity.value)
		if !changesTableLookup && !changesAlias && !matchesAlias && !reachesDescendant &&
			earlierTable != identity && changedIdentity != identity {
			continue
		}
		if hasSavepointRollback && mayBeRolledBackToSavepoint(currentTransaction, index) {
			continue
		}
		if changesTableLookup || changesAlias {
			return history
		}
		// Other callback scopes may have rolled back. Ignore changes that do not affect this proof.
		if !inActiveScope(earlier, operation) {
			if changesEvidence(earlier, operation, reachesDescendant) {
				return history
			}
			continue
		}
		if changedIdentity == identity {
			if !earlierTable.truthy() || containsPlaceholder(earlier.Table) ||
				(earlier.PostgresNewSchema.truthy() && !earlier.TableSchema.truthy()) {
				return history
			}
			identity = earlierTable
			continue
		}
		if changedIdentity.truthy() || earlier.Kind == "drop-table" {
			return history
		}
		history = append(history, historyEntry{earlier: earlier, reachesDescendant: reachesDescendant, matchesAlias: matchesAlias})
		if earlier.Kind == "create-table" && !earlier.CreateIfAbsent {
			return history
		}
	}
	return history
}

func defaultHistory(operation *migrationOperation, unit *unit) []historyEntry {
	trackDescendants := operation.Kind == "lock-table-access-exclusive" && !operation.OnlyParent
	return tableHistoryInCurrentTransaction(operation, unit, operation.identity(), trackDescendants)
}

func newChildAttachments(attachment *migrationOperation, lock *migrationOperation, unit *unit) ([]*migrationOperation, bool) {
	var child tableIdentity
	switch {
	case attachment.PostgresPartitionChild != nil:
		child = *attachment.PostgresPartitionChild
	case attachment.PostgresInheritanceParent != nil:
		child = attachment.identity()
	default:
		return nil, false
	}
	if containsPlaceholder(child.Table) {
		return nil, false
	}
	var descendants []*migrationOperation
	for _, entry := range tableHistoryInCurrentTransaction(lock, unit, child, true) {
		if entry.reachesDescendant {
			descendants = append(descendants, entry.earlier)
		}
		if entry.earlier.Kind == "create-table" && !entry.earlier.CreateIfAbsent {
			// A later creation with the same name cannot prove which relation was attached.
			if entry.earlier.position < attachment.position {
				return descendants, true
			}
			return nil, false
		}
	}
	return nil, false
}

const maxDescendantChecks = 32

func attachedSubtreeWasCreatedInTransaction(attachment *migrationOperation, lock *migrationOperation, unit *unit) bool {
	pending := []*migrationOperation{attachment}
	checked := map[*migrationOperation]bool{}
	for index := 0; index < len(pending); index++ {
		current := pending[index]
		if checked[current] {
			continue
		}
		if len(checked) >= maxDescendantChecks {
			return false
		}
		checked[current] = true
		descendants, ok := newChildAttachments(current, lock, unit)
		if !ok {
			return false
		}
		pending = append(pending, descendants...)
	}
	return true
}
