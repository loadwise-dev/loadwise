package schema

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type constraintChange struct {
	table, name, usingIndex string
}

var attachUnique = jsre.MustCompile(`^ADD\s+CONSTRAINT\s+(["\w]+)\s+UNIQUE\s+USING\s+INDEX\s+(["\w]+)$`, "i")

var guardedIndexDrop = jsre.MustCompile(`\bcontype\s+IS\s+DISTINCT\s+FROM\s+'u'\s*\)\s*THEN\s+DROP\s+INDEX\s+IF\s+EXISTS\s+(\w+)\s*;\s*$`, "i")

// A repair for a standalone index cannot run if the same name already
// belongs to a unique constraint. Only accept the adjacent catalog guard.
func guardedIndexReplacement(text string, at int) string {
	const guardWindow = 2048
	head := text[max(0, at-guardWindow):at]
	if !strings.Contains(head, "pg_constraint") || !strings.Contains(head, "IF EXISTS") {
		return ""
	}
	if match := guardedIndexDrop.Exec(head); match != nil {
		name := identifierSpelling(group(match, 1))
		if strings.Contains(head, ".relname = '"+name+"'") {
			return name
		}
	}
	return ""
}

func attachedConstraints(statements []alterTableStatement) []migrationEvent {
	var events []migrationEvent
	for _, statement := range statements {
		for _, clause := range statement.constraintClauses {
			if match := attachUnique.Exec(clause); match != nil {
				change := &constraintChange{table: statement.table, name: identifierSpelling(group(match, 1)), usingIndex: identifierSpelling(group(match, 2))}
				events = append(events, migrationEvent{at: statement.at, change: change})
			}
		}
	}
	return events
}

type postgresHistories map[string]bool

func (histories postgresHistories) applies(files vfs.FS, root, filename string, owner *string, event migrationEvent) bool {
	if owner == nil || !strings.HasSuffix(filename, ".sql") {
		return false
	}
	implicit := event.create != nil && event.create.Constraint && event.create.Name == ""
	if !implicit && event.change == nil && len(event.drop) == 0 {
		return false
	}
	if _, known := histories[*owner]; !known {
		histories[*owner] = postgresHistory(files, root, *owner)
	}
	return histories[*owner]
}

// A history's own dialect or nearest package takes precedence over a workspace driver.
func postgresHistory(files vfs.FS, root, owner string) bool {
	for _, folder := range []string{owner, dirname(owner)} {
		if dialect := MigrationDialect(folder); dialect != "" {
			return dialect == "postgres"
		}
	}
	for folder := owner; system.IsPathInsideOrEqual(root, folder); folder = dirname(folder) {
		if files.FileExists(joinPath(folder, "package.json")) {
			return MigrationPackageDialect(files, folder) == "postgres"
		}
		if folder == root || folder == dirname(folder) {
			break
		}
	}
	return false
}

func indexSpelling(index model.LiveIndex) string {
	if index.Constraint && index.Spelling == "" {
		return index.Name
	}
	return index.Spelling
}

// Keep the name for replay only. The declaration has no explicit spelling to
// offer in a DROP suggestion. Do not guess generated collision suffixes.
func implicitUniqueName(index model.LiveIndex) string {
	const maxIdentifierBytes = 63
	if !index.PlainKeys || len(index.Keys) == 0 {
		return ""
	}
	name := identifierSpelling(index.Table)
	if index.Primary {
		if len(name)+len("_pkey") > maxIdentifierBytes {
			return ""
		}
		return name + "_pkey"
	}
	const maxBase = maxIdentifierBytes - len("_key")
	tableBytes := len(name)
	for position, key := range index.Keys {
		if key.Column == "" || key.Spelling == "" || key.Opclass != "" || key.Ordering != "" {
			return ""
		}
		name += "_" + key.Spelling
		if len(name) > maxBase {
			// PostgreSQL shortens the longer component. Only handle the
			// unambiguous case of clipping the last ASCII column.
			columnBytes := maxBase - tableBytes - 1
			if tableBytes >= columnBytes || position != len(index.Keys)-1 ||
				len(name)-len(key.Spelling) >= maxBase || utf8.RuneCountInString(name) != len(name) {
				return ""
			}
			name = name[:maxBase]
		}
	}
	return name + "_key"
}

func addImplicitUnique(live []model.LiveIndex, created model.LiveIndex, replacement string, sameDirectory func(model.LiveIndex) bool) []model.LiveIndex {
	created.Name = implicitUniqueName(created)
	if created.Name == "" {
		return append(live, created)
	}
	prior := slices.IndexFunc(live, func(index model.LiveIndex) bool {
		return indexSpelling(index) == created.Name && sameDirectory(index) && samePostgresTable(index.Table, created.Table)
	})
	if prior >= 0 {
		if replacement == created.Name && live[prior].Constraint {
			return live
		}
		// A collision would receive a generated suffix. Do not guess it.
		created.Name = ""
	}
	return append(live, created)
}

func samePostgresTable(first, second string) bool {
	if first == second {
		return true
	}
	firstSchema, firstTable, firstQualified := strings.Cut(first, ".")
	secondSchema, secondTable, secondQualified := strings.Cut(second, ".")
	return firstQualified == secondQualified && identifierSpelling(firstSchema) == identifierSpelling(secondSchema) &&
		identifierSpelling(firstTable) == identifierSpelling(secondTable)
}

func plainUniqueIndex(index model.LiveIndex) bool {
	if !index.Unique || index.Constraint || index.Partial || !index.PlainKeys ||
		(index.Method != "" && index.Method != "btree") || index.PossibleRename || index.ConditionalRebuild {
		return false
	}
	return len(index.Keys) > 0 && !slices.ContainsFunc(index.Keys, func(key model.ParsedKey) bool {
		return key.Column == "" || key.Opclass != "" || key.Ordering != ""
	})
}

// Dumps qualify the default schema even where later scripts do not.
// A second relation with this spelling makes the search path ambiguous.
func resolvePrimaryDrop(live []model.LiveIndex, change constraintChange, sameDirectory func(model.LiveIndex) bool) string {
	tableName := identifierSpelling(change.table)
	if change.usingIndex != "" || strings.Contains(change.table, ".") || change.name != tableName+"_pkey" {
		return change.table
	}
	table := change.table
	for _, index := range live {
		if !sameDirectory(index) || identifierSpelling(index.Table) != tableName {
			continue
		}
		// An ordinary index without a schema does not establish a second table.
		if !strings.Contains(index.Table, ".") && !index.Primary && indexSpelling(index) != change.name {
			continue
		}
		if !samePostgresTable(index.Table, "public."+change.table) {
			return change.table
		}
		if index.Primary && indexSpelling(index) == change.name {
			table = index.Table
		}
	}
	return table
}

func applyConstraintChange(live []model.LiveIndex, change constraintChange, sameDirectory func(model.LiveIndex) bool) []model.LiveIndex {
	change.table = resolvePrimaryDrop(live, change, sameDirectory)
	for position, index := range live {
		if !sameDirectory(index) || !samePostgresTable(index.Table, change.table) {
			continue
		}
		if change.usingIndex == "" {
			if index.Constraint && indexSpelling(index) == change.name {
				return slices.Delete(live, position, position+1)
			}
			continue
		}
		if index.Spelling != change.usingIndex || !plainUniqueIndex(index) {
			continue
		}
		// UNIQUE USING INDEX transfers the existing index to the named constraint.
		live[position].Constraint = true
		live[position].Name = strings.ToLower(change.name)
		live[position].Spelling = change.name
		break
	}
	return live
}
