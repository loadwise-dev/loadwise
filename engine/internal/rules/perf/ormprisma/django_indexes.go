package ormprisma

import (
	"regexp"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
)

const djangoJoinTableReason = "Django creates this index for the join table of a ManyToManyField, and no field option leaves it out. Only an explicit `through` model can."

var (
	// The headings that `manage.py sqlmigrate` writes above the statements of each operation.
	djangoOperation = regexp.MustCompile(`(?m)^-- (?:Create model \w+|Add field \w+ to \w+|Alter field \w+ on \w+|(?:Create|Add) (?:index|constraint) \S+ on )`)
	// Django ends the name of an index it adds for a field with a digest. Indexes that a model names end in `_idx`.
	djangoFieldIndex = regexp.MustCompile(`_[0-9a-f]{8}$`)
	// The table of a ManyToManyField without a `through` model: a key and one reference to each side.
	djangoJoinColumns = regexp.MustCompile(`^\("id" [^,()]+, "\w+_id" [^,]+, "\w+_id" [^,]+\);`)
)

// explainDjangoIndex points a finding in the SQL that Django printed for a migration at the model, where the index
// is decided.
func explainDjangoIndex(finding *rule.Finding, index comparableIndex, text string) {
	if len(index.keys) != 1 || !strings.HasSuffix(index.keys[0].Column, "_id") || index.unique || index.possibleRename || index.conditionalRebuild ||
		!djangoFieldIndex.MatchString(index.name) ||
		!strings.HasSuffix(index.file, ".sql") || !djangoOperation.MatchString(text) {
		return
	}
	table := schema.TableSpelling(index.table)
	if isDjangoJoinTable(table, text) {
		if finding.String("contextualReason") == "" {
			finding.Set("contextualReason", djangoJoinTableReason)
		}
		return
	}
	field := strings.TrimSuffix(index.keys[0].Column, "_id")
	finding.Set("message", capitalized(indexLabel(index))+" on `"+table+"` is covered by "+finding.String("coveringIndex")+
		". Django adds it for the `"+field+"` foreign key, so change the model and not this SQL.")
	finding.Set("suggestion", "Set `db_index=False` on the `"+field+"` field of the Django model, then run `makemigrations`.")
}

func isDjangoJoinTable(table, text string) bool {
	before, columns, created := strings.Cut(text, `CREATE TABLE "`+table+`" `)
	if !created || !djangoJoinColumns.MatchString(columns) {
		return false
	}
	// The first table under this heading is the model's own, whatever its columns are.
	heading := before[strings.LastIndex(before, "\n-- ")+1:]
	return !strings.HasPrefix(heading, "-- Create model ") || strings.Contains(heading, "CREATE TABLE ")
}
