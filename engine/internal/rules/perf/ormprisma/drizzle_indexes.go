package ormprisma

import (
	"fmt"
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schemadrizzle"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Compare database names. The source may call a property userId when the migration says user_id.
type drizzleIndex struct {
	name            string
	columns         []string
	unique, primary bool
	constraint      bool
}

func physicalIndex(index comparableIndex, table *model.SchemaTable) drizzleIndex {
	result := drizzleIndex{name: index.name, unique: index.unique, primary: index.primary, constraint: index.constraint && !index.primary}
	for _, key := range index.keys {
		if key.Opclass != "" || key.Ordering != "" || key.direction != "" {
			return drizzleIndex{}
		}
		column := key.Column
		if table != nil {
			declared, ok := table.Columns.Get(column)
			if !ok || declared.DbName == "" {
				return drizzleIndex{}
			}
			column = declared.DbName
		} else if key.Spelling != "" {
			column = key.Spelling
		}
		result.columns = append(result.columns, column)
	}
	return result
}

func drizzlePair(dialect, table string, index, covering drizzleIndex) string {
	if index.name == "" || len(index.columns) == 0 || len(covering.columns) == 0 {
		return ""
	}
	// An unnamed column .unique() and an unnamed composite primary key get names from the database columns.
	if covering.primary {
		covering.name = ""
	} else if covering.constraint && covering.name == "" {
		covering.name = table + "_" + strings.Join(covering.columns, "_") + "_unique"
	} else if covering.name == "" {
		return ""
	}
	// SQLite emits a separate unique index for a column declared with .unique().
	if dialect == "sqlite" {
		index.constraint, covering.constraint = false, false
	}
	return fmt.Sprintf("%s %q %#v %#v", dialect, table, index, covering)
}

func exportedDrizzleTable(call *ast.Node) bool {
	declaration := call.Parent
	if !ast.IsVariableDeclaration(declaration) || !ast.IsVariableDeclarationList(declaration.Parent) {
		return false
	}
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsSourceFile(statement.Parent) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	if ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport) {
		return true
	}
	for _, sibling := range statement.Parent.AsSourceFile().Statements.Nodes {
		if !ast.IsExportDeclaration(sibling) {
			continue
		}
		export := sibling.AsExportDeclaration()
		if export.IsTypeOnly || export.ModuleSpecifier != nil || export.ExportClause == nil || !ast.IsNamedExports(export.ExportClause) {
			continue
		}
		for _, specifier := range export.ExportClause.AsNamedExports().Elements.Nodes {
			if !specifier.IsTypeOnly() && specifier.PropertyNameOrName().Text() == declaration.Name().Text() {
				return true
			}
		}
	}
	return false
}

// Source and migration order can choose different covering indexes. Accept only covers the source actually declares.
func recordDrizzleSource(finding *rule.Finding, table *model.SchemaTable, indexes []comparableIndex, index comparableIndex) {
	if index.name == "" || table.DbName != table.Name {
		return
	}
	physical := physicalIndex(index, table)
	position := slices.IndexFunc(indexes, func(item comparableIndex) bool { return item.line == index.line && item.name == index.name })
	var pairs []string
	const maxCovers = 8
	for candidatePosition, candidate := range indexes {
		if candidate.name == index.name || !isCoveredBy(index, position, candidate, candidatePosition) {
			continue
		}
		if pair := drizzlePair(table.Dialect, table.Name, physical, physicalIndex(candidate, table)); pair != "" {
			pairs = append(pairs, pair)
			if len(pairs) == maxCovers {
				break
			}
		}
	}
	if len(pairs) > 0 {
		finding.SetPlan(schemadrizzle.IndexSourcePlan, pairs)
	}
}

const drizzleBreakpoint = "--> statement-breakpoint"

func (snapshots drizzleSnapshots) record(files vfs.FS, finding *rule.Finding, found redundantIndex, text string) {
	index, covering := found.index, found.covering
	if index.name == "" || !strings.HasSuffix(index.file, ".sql") || !strings.HasSuffix(covering.file, ".sql") ||
		path.Dir(index.file) != path.Dir(covering.file) || schema.TableSpelling(index.table) != schema.TableSpelling(covering.table) ||
		strings.Contains(index.table, ".") || strings.Contains(covering.table, ".") || index.searchPath != "" || covering.searchPath != "" ||
		index.possibleRename || covering.possibleRename || index.conditionalRebuild || covering.conditionalRebuild ||
		!strings.Contains(text, drizzleBreakpoint) {
		return
	}
	pair := index.file + "\x00" + covering.file
	snapshot, read := snapshots[pair]
	if !read {
		snapshot = snapshots.readMigration(files, index.file, covering.file)
		snapshots[pair] = snapshot
	}
	if snapshot == nil {
		return
	}
	table := schema.TableSpelling(index.table)
	actual, cover := physicalIndex(index, nil), physicalIndex(covering, nil)
	if snapshot.firstRetained > 0 && (cover.name == "" || strings.Contains(snapshot.procedures, strings.ToLower(actual.name)) || strings.Contains(snapshot.procedures, strings.ToLower(cover.name))) {
		return
	}
	cover, matched := snapshot.matchCover(table, actual, cover)
	if !matched || repairsTable(text, table, actual.name, cover.name) {
		return
	}
	if index.file != covering.file {
		coverText, ok := files.ReadFile(covering.file)
		if !ok || !strings.Contains(coverText, drizzleBreakpoint) || repairsTable(coverText, table, actual.name, cover.name) {
			return
		}
	}
	finding.SetPlan(schemadrizzle.IndexMigrationPlan, drizzlePair(snapshot.Dialect, table, actual, cover))
}

var proceduralBlock = regexp.MustCompile(`(?i)\bDO\b`)

// A journal can include hand-written blocks repairing a table's keys.
func repairsTable(text string, names ...string) bool {
	for statement := range strings.SplitSeq(text, drizzleBreakpoint) {
		if !proceduralBlock.MatchString(statement) {
			continue
		}
		lower := strings.ToLower(statement)
		for _, name := range names {
			if name != "" && strings.Contains(lower, strings.ToLower(name)) {
				return true
			}
		}
	}
	return false
}
