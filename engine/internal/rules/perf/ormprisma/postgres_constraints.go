package ormprisma

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// DrizzleInlineConstraintPlan carries a Drizzle table and the columns of a unique constraint that repeats its
// primary key, so that the migration history can show whether PostgreSQL ever built a second index.
const DrizzleInlineConstraintPlan = "drizzleInlineConstraint"

const postgresSharedIndexReason = "PostgreSQL builds a single index for constraints on the same columns in one CREATE TABLE statement, " +
	"so this statement creates no second index. That index can carry the name of the constraint called redundant here, so check before dropping it by name."

// Constraints that differ in these options keep an index each. The option can follow others, such as WITH (fillfactor = 70).
var distinctConstraintOption = regexp.MustCompile(`(?i)\b(?:UNIQUE|PRIMARY\s+KEY)\b(?:\([^)]*\)|[^,()])*?\b(?:DEFERRABLE|INITIALLY|INCLUDE|NULLS\s+NOT\s+DISTINCT)\b`)

// DrizzleIntrospectionNote heads a migration that drizzle-kit wrote from a live database. Two constraints listed there
// are two that the database really holds, each with its index, whatever running the statement again would build.
const DrizzleIntrospectionNote = "file was generated after introspecting the database"

func postgresSharesIndex(found redundantIndex, dialect, text string) bool {
	index := found.index
	return dialect == "postgres" && index.fromCreateTable && found.covering.fromCreateTable &&
		index.engines.isEvery() && !index.unprovenEngine && mayShareConstraintIndex(found, dialect) &&
		!strings.Contains(text, DrizzleIntrospectionNote) &&
		!distinctConstraintOption.MatchString(firstStatement(jskit.SliceFrom(text, index.at)))
}

// The text up to the first semicolon that no quote encloses.
func firstStatement(text string) string {
	var quote rune
	for position, character := range text {
		switch {
		case quote != 0:
			if character == quote {
				quote = 0
			}
		case character == '\'' || character == '"':
			quote = character
		case character == ';':
			return text[:position]
		}
	}
	return text
}

// Database names of the columns, for a unique constraint that repeats the primary key of a PostgreSQL table.
func inlineConstraintPlan(table *model.SchemaTable, indexes []comparableIndex, index comparableIndex, dialect string) []string {
	if dialect != "postgres" || table.DbName == "" {
		return nil
	}
	columns := physicalIndex(index, table).columns
	if len(columns) == 0 || !repeatsPrimaryKey(indexes, index) {
		return nil
	}
	return append([]string{table.DbName}, columns...)
}

func repeatsPrimaryKey(indexes []comparableIndex, index comparableIndex) bool {
	if !index.constraint {
		return false
	}
	for _, candidate := range indexes {
		if candidate.primary && len(candidate.keys) == len(index.keys) && startsWithKeys(candidate, index) {
			return true
		}
	}
	return false
}

func primaryKeyDuplicateAdvice(index comparableIndex) string {
	return "Review the declaration: keep the primary key and remove the unique constraint on " + keyList(index) + ". Check foreign keys that reference these " +
		"columns first, since one can depend on the unique constraint's index, and follow the project's database change process."
}
