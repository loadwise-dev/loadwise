package schema

import (
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

// Only a forward change in the same changelog can invalidate a SQL seed. A
// similarly named file or a rollback is not evidence of the final schema.
func filterLiquibaseDrops(fileSystem vfs.FS, changelogs []string, engines map[string]string, live []model.LiveIndex) []model.LiveIndex {
	seeds := map[string]*liquibaseSeed{}
	for i := range live {
		index := &live[i]
		if index.Directory == nil || !strings.HasSuffix(index.File, ".sql") {
			continue
		}
		dialect := MigrationDialect(engines[index.File])
		if dialect == "" {
			continue
		}
		seed := seeds[index.File]
		if seed == nil {
			seed = &liquibaseSeed{dialect: dialect, tables: map[string][]*model.LiveIndex{}}
			seeds[index.File] = seed
		}
		table := TableKey(index.Table)
		lowerTable := strings.ToLower(index.Table)
		if !strings.ContainsAny(index.Table, "\"`[") && (lowerTable == table || (dialect == "postgres" && lowerTable == "public."+table)) {
			seed.tables[table] = append(seed.tables[table], index)
		}
	}
	for _, file := range changelogs {
		info := fileSystem.Stat(file)
		if info == nil || info.Size() > maxMigrationBytes {
			continue
		}
		source, ok := fileSystem.ReadFile(file)
		if !ok || !strings.Contains(source, "sqlFile") || !strings.Contains(source, "drop") {
			continue
		}
		doc := yamlkit.ParseDocument(source, nil)
		log := yamlkit.AsSeq(doc.Get("databaseChangeLog", false))
		if len(doc.Errors) == 0 && log != nil {
			applyLiquibaseLog(file, log, seeds)
		}
	}
	return slices.DeleteFunc(live, func(index model.LiveIndex) bool { return index.File == "" })
}

type liquibaseSeed struct {
	dialect string
	tables  map[string][]*model.LiveIndex
}

func liquibaseMap(entry any, key string) *yamlkit.Map {
	wrapper := yamlkit.AsMap(entry)
	if wrapper == nil {
		return nil
	}
	return yamlkit.AsMap(wrapper.Get(key, false))
}

func liquibaseValue(fields *yamlkit.Map, key string) string {
	value, _ := fields.Get(key, false).(string)
	return value
}

func matchesLiquibaseDB(fields *yamlkit.Map, dialect string) bool {
	if !fields.Has("dbms") {
		return true
	}
	for _, name := range strings.Split(liquibaseValue(fields, "dbms"), ",") {
		if MigrationDialect(strings.TrimSpace(name)) == dialect {
			return true
		}
	}
	return false
}

// Keep changes scoped to sqlFile paths already reached in this document.
func applyLiquibaseLog(file string, log *yamlkit.Seq, seeds map[string]*liquibaseSeed) {
	active := map[*liquibaseSeed]map[*model.LiveIndex]bool{}
	applyChange := func(set, change *yamlkit.Map) {
		if sql := yamlkit.AsMap(change.Get("sqlFile", false)); sql != nil {
			seed := seeds[joinPath(dirname(file), liquibaseValue(sql, "path"))]
			if seed != nil && sql.Get("relativeToChangelogFile", false) == true && (set.Has("dbms") || sql.Has("dbms")) &&
				matchesLiquibaseDB(set, seed.dialect) && matchesLiquibaseDB(sql, seed.dialect) {
				active[seed] = map[*model.LiveIndex]bool{}
			}
			return
		}
		for seed, pending := range active {
			if !set.Has("preConditions") && matchesLiquibaseDB(set, seed.dialect) {
				seed.apply(file, change, pending)
			}
		}
	}
	for _, entry := range log.Items {
		set := liquibaseMap(entry, "changeSet")
		if set == nil || set.Has("context") || set.Has("contextFilter") || set.Has("labels") || set.Has("ignore") {
			continue
		}
		changes := yamlkit.AsSeq(set.Get("changes", false))
		if changes == nil {
			continue
		}
		for _, item := range changes.Items {
			change := yamlkit.AsMap(item)
			if change == nil || len(change.Items) != 1 {
				continue
			}
			applyChange(set, change)
		}
	}
}

var liquibaseColumns = regexp.MustCompile(`^[a-zA-Z_]\w*(?:\s*,\s*[a-zA-Z_]\w*)*$`)

// Replace only the slot dropped in this history. A later constraint on this
// table may still cover the shorter key, even if its name changed.
func (seed *liquibaseSeed) apply(file string, change *yamlkit.Map, pending map[*model.LiveIndex]bool) {
	key := yamlkit.AsScalar(change.Items[0].Key)
	fields := yamlkit.AsMap(change.Items[0].Value)
	if key == nil || fields == nil || fields.Has("schemaName") || fields.Has("catalogName") || !matchesLiquibaseDB(fields, seed.dialect) {
		return
	}
	table := TableKey(liquibaseValue(fields, "tableName"))
	constraint := liquibaseValue(fields, "constraintName")
	constraintKey := strings.ToLower(constraint)
	name := liquibaseValue(fields, "indexName")
	nameKey := strings.ToLower(name)
	for _, index := range seed.tables[table] {
		switch key.Value {
		case "dropTable":
			delete(pending, index)
		case "dropIndex":
			if index.File == "" || index.Constraint || nameKey == "" || index.Name != nameKey {
				continue
			}
			pending[index] = true
		case "dropUniqueConstraint":
			if index.File == "" || !index.Constraint || !index.Unique || index.Primary || constraintKey == "" || index.Name != constraintKey {
				continue
			}
			pending[index] = true
		case "addUniqueConstraint", "createIndex":
			if !pending[index] || index.Constraint != (key.Value == "addUniqueConstraint") {
				continue
			}
			replacementName, replacementKey := name, nameKey
			if index.Constraint {
				replacementName, replacementKey = constraint, constraintKey
			} else if index.Name != nameKey {
				continue
			}
			delete(pending, index)
			columns := liquibaseReplacementColumns(fields, index.Constraint)
			if replacementName != "" && liquibaseColumns.MatchString(columns) {
				index.File, index.At = file, change.Range[0]
				index.IndexCreation = model.IndexCreation{
					Table: index.Table, Name: replacementKey, Spelling: replacementName, Keys: readKeys(columns),
					Unique: index.Constraint || fields.Get("unique", false) == true, Constraint: index.Constraint, PlainKeys: true,
				}
			}
			return
		default:
			return
		}
		index.File = ""
	}
}

func liquibaseReplacementColumns(fields *yamlkit.Map, constraint bool) string {
	if constraint {
		return liquibaseValue(fields, "columnNames")
	}
	columns := yamlkit.AsSeq(fields.Get("columns", false))
	if columns == nil || fields.Has("using") {
		return ""
	}
	names := []string{}
	for _, entry := range columns.Items {
		column := liquibaseMap(entry, "column")
		if column == nil || len(column.Items) != 1 {
			return ""
		}
		names = append(names, liquibaseValue(column, "name"))
	}
	return strings.Join(names, ",")
}
