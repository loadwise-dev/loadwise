package migrations

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
)

// checkName keys a CHECK (col IS NOT NULL). PostgreSQL names unnamed checks itself, so the TypeScript registry keys
// them by a fresh Symbol: symbol is then a positive serial and name is unused.
type checkName struct {
	name   text
	symbol int
}

type notNullCheck struct {
	column    string
	validated bool
}

// postgresRegistry is PostgresRegistry: what the rules know about the schema after the migrations scanned so far.
// The order of its maps never shows in a finding, so Go maps stand in for the Maps.
type postgresRegistry struct {
	columnTypes   map[string]map[text]*columnType
	notNullChecks map[string]map[checkName]*notNullCheck
	indexTables   map[string]tableIdentity
	domains       map[domainName]*domainConstraints
	symbols       int
}

func newPostgresRegistry() *postgresRegistry {
	return &postgresRegistry{
		columnTypes:   map[string]map[text]*columnType{},
		notNullChecks: map[string]map[checkName]*notNullCheck{},
		indexTables:   map[string]tableIdentity{},
		domains:       map[domainName]*domainConstraints{},
	}
}

func (r *postgresRegistry) newSymbol() checkName {
	r.symbols++
	return checkName{symbol: r.symbols}
}

// mapEntries decodes the exporter's {$map: [[key, value], ...]}.
func mapEntries(data json.RawMessage, visit func(key json.RawMessage, value json.RawMessage) error) error {
	var encoded struct {
		Entries []json.RawMessage `json:"$map"`
	}
	if err := json.Unmarshal(data, &encoded); err != nil {
		return err
	}
	for _, entry := range encoded.Entries {
		var pair []json.RawMessage
		if err := json.Unmarshal(entry, &pair); err != nil || len(pair) != 2 {
			return rule.Unsupported("a recorded registry entry is not a key and a value")
		}
		if err := visit(pair[0], pair[1]); err != nil {
			return err
		}
	}
	return nil
}

// decodePostgresRegistry reads the registry the exporter recorded before the call. JSON.stringify writes a Symbol
// key as null, so a null check name is an unnamed check.
func decodePostgresRegistry(data json.RawMessage) (*postgresRegistry, error) {
	var fields struct {
		ColumnTypes   json.RawMessage `json:"columnTypes"`
		NotNullChecks json.RawMessage `json:"notNullChecks"`
		IndexTables   json.RawMessage `json:"indexTables"`
	}
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, rule.Unsupported("the recorded PostgreSQL registry does not decode: %v", err)
	}
	registry := newPostgresRegistry()
	err := mapEntries(fields.ColumnTypes, func(key json.RawMessage, value json.RawMessage) error {
		var table string
		if err := json.Unmarshal(key, &table); err != nil {
			return err
		}
		columns := map[text]*columnType{}
		registry.columnTypes[table] = columns
		return mapEntries(value, func(key json.RawMessage, value json.RawMessage) error {
			var column text
			var columnType *columnType
			if err := json.Unmarshal(key, &column); err != nil {
				return err
			}
			if err := json.Unmarshal(value, &columnType); err != nil {
				return err
			}
			columns[column] = columnType
			return nil
		})
	})
	if err == nil {
		err = mapEntries(fields.NotNullChecks, func(key json.RawMessage, value json.RawMessage) error {
			var table string
			if err := json.Unmarshal(key, &table); err != nil {
				return err
			}
			checks := map[checkName]*notNullCheck{}
			registry.notNullChecks[table] = checks
			return mapEntries(value, func(key json.RawMessage, value json.RawMessage) error {
				var name text
				var check struct {
					Column    string `json:"column"`
					Validated bool   `json:"validated"`
				}
				if err := json.Unmarshal(key, &name); err != nil {
					return err
				}
				if err := json.Unmarshal(value, &check); err != nil {
					return err
				}
				id := checkName{name: name}
				if name.kind == nullText {
					id = registry.newSymbol()
				}
				checks[id] = &notNullCheck{column: check.Column, validated: check.Validated}
				return nil
			})
		})
	}
	if err == nil {
		err = mapEntries(fields.IndexTables, func(key json.RawMessage, value json.RawMessage) error {
			var index string
			var table tableIdentity
			if err := json.Unmarshal(key, &index); err != nil {
				return err
			}
			if err := json.Unmarshal(value, &table); err != nil {
				return err
			}
			registry.indexTables[index] = table
			return nil
		})
	}
	if err != nil {
		return nil, rule.Unsupported("the recorded PostgreSQL registry does not decode: %v", err)
	}
	return registry, nil
}

func postgresTableIdentity(identity tableIdentity) text {
	return tableKey(identity.Table, "postgres", identity.TableSchema)
}

func tableEntry[K comparable, V any](tables map[string]map[K]V, table string) map[K]V {
	if existing, ok := tables[table]; ok {
		return existing
	}
	created := map[K]V{}
	tables[table] = created
	return created
}

// renameEntry moves an entry to a new key, or forgets it when there is no new key. As in TypeScript the new key is
// set before the old one is deleted, so a rename onto the same key forgets the entry.
func renameEntry[K comparable, V any](entries map[K]V, from K, to K, hasTo bool) {
	entry, ok := entries[from]
	if !ok {
		return
	}
	if hasTo {
		entries[to] = entry
	}
	delete(entries, from)
}

func updateColumnChecks(checks map[checkName]*notNullCheck, column text, replacement text) {
	for name, check := range checks {
		if column.truthy() && check.column != column.value {
			continue
		}
		if column.truthy() && replacement.truthy() {
			check.column = replacement.value
		} else {
			delete(checks, name)
		}
	}
}

func updateConstraintName(checks map[checkName]*notNullCheck, oldName text, newName text) {
	if checks == nil {
		return
	}
	if _, ok := checks[checkName{name: oldName}]; ok {
		renameEntry(checks, checkName{name: oldName}, checkName{name: newName}, newName.truthy())
		return
	}
	// PostgreSQL picks names for unnamed checks. An unknown name may refer to any one of them.
	for name := range checks {
		if name.symbol != 0 {
			delete(checks, name)
		}
	}
}

// renameIndexTable repoints (or, without a new identity, forgets) the indexes of a renamed or dropped table.
func renameIndexTable(indexTables map[string]tableIdentity, from string, to *tableIdentity) {
	for index, table := range indexTables {
		if postgresTableIdentity(table) != someText(from) {
			continue
		}
		if to != nil {
			indexTables[index] = *to
		} else {
			delete(indexTables, index)
		}
	}
}

// mayBeRolledBackToSavepoint: a rollback only reverts operations after its savepoint was created. An unknown savepoint
// might revert any earlier operation.
func mayBeRolledBackToSavepoint(earlier []*migrationOperation, operationPosition int) bool {
	type savepoint struct {
		name     text
		position int
	}
	var savepoints []savepoint
	for position, operation := range earlier {
		if !operation.SavepointAction.truthy() {
			continue
		}
		if operation.SavepointAction.is("create") {
			savepoints = append(savepoints, savepoint{name: operation.SavepointName, position: position})
			continue
		}
		index := lastSavepoint(savepoints, operation.SavepointName, func(s savepoint) text { return s.name })
		if operation.SavepointAction.is("release") {
			if index != -1 {
				savepoints = savepoints[:index]
			}
			continue
		}
		if index == -1 {
			if position > operationPosition {
				return true
			}
			continue
		}
		if position > operationPosition && savepoints[index].position < operationPosition {
			return true
		}
		savepoints = savepoints[:index+1]
	}
	return false
}

type indexTarget struct {
	table   tableIdentity
	created bool
	emptied bool
}

func indexTargetContext(target droppedIndex, earlier []*migrationOperation, registry *postgresRegistry, emptiedTables map[text]bool) *indexTarget {
	index := tableKey(target.Name, "postgres", target.Schema)
	if !index.truthy() {
		return nil
	}
	// A bare name could resolve to a different index earlier in the server search path.
	table, ok := registry.indexTables[index.value]
	if !ok {
		return nil
	}
	tableIdentity := postgresTableIdentity(table)
	// An unqualified index lookup refers to the search path in effect at this statement.
	lastSearchPathChange := -1
	for position := len(earlier) - 1; position >= 0; position-- {
		if earlier[position].ChangesSearchPath {
			lastSearchPathChange = position
			break
		}
	}
	recent := earlier
	if !target.Schema.truthy() {
		recent = earlier[lastSearchPathChange+1:]
	}
	// Truncation evidence recorded before a search-path change may describe a different index's table.
	searchPathChanged := !target.Schema.truthy() && lastSearchPathChange >= 0
	// The registry cannot undo a rename that a savepoint rollback reverted, so it may map this index to a name that
	// now belongs to another table. A bare name may match any schema, a qualified one only its own.
	renameMayBeRolledBack := false
	for position, operation := range earlier {
		if operation.Kind == "rename-table" &&
			(operation.Table == table.Table || operation.NewName == table.Table) &&
			(!target.Schema.truthy() || !operation.TableSchema.truthy() || operation.TableSchema == target.Schema) &&
			mayBeRolledBackToSavepoint(earlier, position) {
			renameMayBeRolledBack = true
			break
		}
	}
	context := &indexTarget{table: table}
	for _, previous := range recent {
		if (previous.CreatedInSameUnit && postgresTableIdentity(previous.identity()) == tableIdentity) ||
			(previous.Kind == "create-index" && tableKey(previous.Index, "postgres", previous.IndexSchema) == index) {
			context.created = true
			break
		}
	}
	context.emptied = !renameMayBeRolledBack && !searchPathChanged && emptiedTables[tableIdentity]
	return context
}

// resolveDroppedIndexTable: for multiple indexes, every target must be proven safe before the statement can be
// exempted.
func resolveDroppedIndexTable(operation *migrationOperation, unit *unit, registry *postgresRegistry) {
	if operation.Kind != "drop-index" || operation.Table.truthy() {
		return
	}
	earlier := unit.operations[:operation.position]
	targets := operation.DropIndexes
	if targets == nil {
		targets = []droppedIndex{{Name: operation.Index, Schema: operation.IndexSchema}}
	}
	if len(targets) == 0 {
		return
	}
	contexts := make([]*indexTarget, len(targets))
	for index, target := range targets {
		contexts[index] = indexTargetContext(target, earlier, registry, operation.emptiedTables)
	}
	if len(contexts) == 1 && contexts[0] != nil {
		operation.Table = contexts[0].table.Table
		operation.TableSchema = contexts[0].table.TableSchema
	}
	created, emptied := true, true
	for _, context := range contexts {
		created = created && context != nil && context.created
		emptied = emptied && context != nil && (context.created || context.emptied)
	}
	operation.CreatedInSameUnit = created
	operation.EmptiedInSameUnit = emptied
}

// A PostgreSQL tableKey is the JSON text of [schema, name]. Reading it as text answers what every operation asks of
// every recorded table without decoding it: a quote inside a name is escaped, so neither test can match inside one.
func isUnqualifiedKey(key string) bool { return strings.HasPrefix(key, "[null,") }

func keyNameEnd(name string) string { return "," + stringify(name) + "]" }

// forgetAliasRecords: a qualified and an unqualified name may be the same table, so a change through one makes what is
// recorded under the other uncertain.
func forgetAliasRecords[E any](records map[string]E, operation *migrationOperation, forgetEntry func(entry E, operation *migrationOperation)) {
	if !operation.Table.isString() {
		return
	}
	tableChanged := operation.Kind == "rename-table" || operation.Kind == "drop-table"
	nameEnd := keyNameEnd(operation.Table.value)
	for key, entry := range records {
		oneIsUnqualified := isUnqualifiedKey(key) != !operation.TableSchema.truthy()
		if !oneIsUnqualified || !strings.HasSuffix(key, nameEnd) {
			continue
		}
		if tableChanged {
			delete(records, key)
		} else {
			forgetEntry(entry, operation)
		}
	}
}

func forgetColumnTypes(types map[text]*columnType, operation *migrationOperation) {
	switch operation.Kind {
	case "add-column", "alter-column-type", "drop-column", "rename-column":
	default:
		return
	}
	delete(types, operation.ColumnName)
	if operation.NewName.truthy() {
		delete(types, operation.NewName)
	}
}

func forgetChecks(checks map[checkName]*notNullCheck, operation *migrationOperation) {
	switch operation.Kind {
	case "drop-column", "rename-column":
		updateColumnChecks(checks, operation.ColumnName, text{})
	case "drop-constraint", "rename-constraint":
		updateConstraintName(checks, operation.ConstraintName, nullValue)
	}
}

// recordOperation applies a schema change in migration order so later rules can use known types, indexes and
// validated checks.
func recordOperation(registry *postgresRegistry, operation *migrationOperation) {
	if operation.domainChange != nil {
		registry.recordDomain(operation.domainChange)
		return
	}
	if operation.Kind == "drop-index" {
		targets := operation.DropIndexes
		if targets == nil {
			targets = []droppedIndex{{Name: operation.Index, Schema: operation.IndexSchema}}
		}
		for _, target := range targets {
			if index := tableKey(target.Name, "postgres", target.Schema); index.truthy() {
				delete(registry.indexTables, index.value)
			}
		}
		return
	}
	identity := postgresTableIdentity(operation.identity())
	if !identity.truthy() {
		return
	}
	table := identity.value
	forgetAliasRecords(registry.columnTypes, operation, forgetColumnTypes)
	forgetAliasRecords(registry.notNullChecks, operation, forgetChecks)
	switch operation.Kind {
	case "create-table":
		for _, column := range operation.Columns {
			tableEntry(registry.columnTypes, table)[column.Name] = column.Type
		}
	case "add-column", "alter-column-type":
		if operation.Type != nil {
			tableEntry(registry.columnTypes, table)[operation.ColumnName] = operation.Type
		}
	case "drop-column":
		if types, ok := registry.columnTypes[table]; ok {
			delete(types, operation.ColumnName)
		}
		updateColumnChecks(registry.notNullChecks[table], operation.ColumnName, text{})
	case "rename-column":
		if types, ok := registry.columnTypes[table]; ok {
			renameEntry(types, operation.ColumnName, operation.NewName, operation.NewName.truthy())
		}
		updateColumnChecks(registry.notNullChecks[table], operation.ColumnName, operation.NewName)
	case "rename-table":
		replacement := tableIdentity{Table: operation.NewName, TableSchema: operation.TableSchema}
		if replacement.Table.nullish() {
			replacement.Table = nullValue
		}
		renamed := postgresTableIdentity(replacement)
		renameEntry(registry.columnTypes, table, renamed.value, renamed.truthy())
		renameEntry(registry.notNullChecks, table, renamed.value, renamed.truthy())
		if renamed.truthy() {
			renameIndexTable(registry.indexTables, table, &replacement)
		} else {
			renameIndexTable(registry.indexTables, table, nil)
		}
	case "drop-table":
		delete(registry.columnTypes, table)
		delete(registry.notNullChecks, table)
		renameIndexTable(registry.indexTables, table, nil)
	case "create-index":
		if index := tableKey(operation.Index, "postgres", operation.IndexSchema); index.truthy() {
			registry.indexTables[index.value] = operation.identity()
		}
	case "add-constraint":
		if operation.CheckNotNullColumn.truthy() {
			name := checkName{name: operation.ConstraintName}
			if operation.ConstraintName.nullish() {
				name = registry.newSymbol()
			}
			tableEntry(registry.notNullChecks, table)[name] = &notNullCheck{
				column:    operation.CheckNotNullColumn.value,
				validated: !operation.NotValid,
			}
		}
	case "drop-constraint", "rename-constraint":
		updateConstraintName(registry.notNullChecks[table], operation.ConstraintName, operation.NewName)
	case "validate-constraint":
		if check := registry.notNullChecks[table][checkName{name: operation.ConstraintName}]; check != nil {
			check.validated = true
		}
	}
}

func hasValidatedNotNullCheck(registry *postgresRegistry, operation *migrationOperation) bool {
	table := postgresTableIdentity(operation.identity())
	if !table.truthy() {
		return false
	}
	for _, check := range registry.notNullChecks[table.value] {
		if check.column == operation.ColumnName.value && operation.ColumnName.isString() && check.validated {
			return true
		}
	}
	return false
}
