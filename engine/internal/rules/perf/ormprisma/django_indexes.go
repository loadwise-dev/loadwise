package ormprisma

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
)

const djangoJoinTableReason = "Django creates this index for the join table of a ManyToManyField, and no field option leaves it out. Only an explicit `through` model can."

var (
	// The headings that `manage.py sqlmigrate` writes above the statements of each operation.
	djangoOperation = regexp.MustCompile(`(?m)^-- (?:Create model \w+|Add field \w+ to \w+|Alter field \w+ on \w+|(?:Create|Add) (?:index|constraint) \S+ on )`)
	// Django ends the name of an index it adds for a field with a digest. Indexes that a model names end in `_idx`.
	djangoIndexDigest = regexp.MustCompile(`_[0-9a-f]{8}$`)
	// The table of a ManyToManyField without a `through` model: a key and one reference to each side.
	djangoJoinColumns = regexp.MustCompile(`^\("id" [^,()]+, "\w+_id" [^,]+, "\w+_id" [^,]+\);`)
)

// Only these operations create the table of a ManyToManyField. `Raw SQL operation` creates what its author wrote.
var djangoTableHeadings = []string{"-- Create model ", "-- Add field ", "-- Alter field "}

// A custom index can also end in eight hex digits. Django's _create_index_name includes the table and
// column, shortening each to at most 26 characters when the full name exceeds PostgreSQL's limit.
func matchesDjangoFieldIndex(name, table, column string) bool {
	digest := djangoIndexDigest.FindString(name)
	if digest == "" {
		return false
	}
	const postgresNameLimit = 63
	const shortenedPartLimit = 26
	fullName := table + "_" + column + digest
	if name == fullName || len(fullName) <= postgresNameLimit {
		return name == fullName
	}
	shortTable := table[:min(len(table), shortenedPartLimit)]
	shortColumn := column[:min(len(column), shortenedPartLimit)]
	return name == shortTable+"_"+shortColumn+digest
}

// explainDjangoIndex points a finding in the SQL that Django printed for a migration at the model, where the index
// is decided.
func explainDjangoIndex(finding *rule.Finding, index comparableIndex, text string) {
	if len(index.keys) != 1 || !strings.HasSuffix(index.keys[0].Column, "_id") || index.unique || index.possibleRename || index.conditionalRebuild ||
		!strings.HasSuffix(index.file, ".sql") {
		return
	}
	table := schema.TableSpelling(index.table)
	column := index.keys[0].Column
	if !matchesDjangoFieldIndex(index.name, table, column) || !djangoOperation.MatchString(text) {
		return
	}
	if isDjangoJoinTable(table, text) {
		if finding.String("contextualReason") == "" {
			finding.Set("contextualReason", djangoJoinTableReason)
		}
		return
	}
	// `external_id` can be a plain field with db_index=True, so only a reference makes it a foreign key.
	if !hasDjangoForeignKey(table, column, text) {
		return
	}
	// The column names the field rather than the attribute, which `db_column` can set apart.
	finding.Set("message", capitalized(indexLabel(index))+" on `"+table+"` is covered by "+finding.String("coveringIndex")+
		". Django adds it for the foreign key in `"+column+"`, so change the model and not this SQL.")
	finding.Set("suggestion", "Set `db_index=False` on the `ForeignKey` of column `"+column+"` in the Django model, then run `makemigrations`.")
}

// hasDjangoForeignKey looks for the constraint in the statements that create or alter the table.
func hasDjangoForeignKey(table, column, text string) bool {
	for _, verb := range []string{`CREATE TABLE "`, `ALTER TABLE "`} {
		statements := strings.Split(text, verb+table+`" `)
		for _, statement := range statements[1:] {
			line, _, _ := strings.Cut(statement, "\n")
			if strings.Contains(line, `FOREIGN KEY ("`+column+`") REFERENCES `) || definesReference(line, column) {
				return true
			}
		}
	}
	return false
}

// definesReference reports a `REFERENCES` within the definition of the column itself.
func definesReference(line, column string) bool {
	_, definition, found := strings.Cut(line, `"`+column+`" `)
	definition, _, _ = strings.Cut(definition, `, "`)
	return found && strings.Contains(definition, " REFERENCES ")
}

func isDjangoJoinTable(table, text string) bool {
	before, columns, created := strings.Cut(text, `CREATE TABLE "`+table+`" `)
	if !created || !djangoJoinColumns.MatchString(columns) {
		return false
	}
	// The first table under this heading is the model's own, whatever its columns are.
	heading := before[strings.LastIndex(before, "\n-- ")+1:]
	if !slices.ContainsFunc(djangoTableHeadings, func(prefix string) bool { return strings.HasPrefix(heading, prefix) }) {
		return false
	}
	return !strings.HasPrefix(heading, "-- Create model ") || strings.Contains(heading, "CREATE TABLE ")
}
