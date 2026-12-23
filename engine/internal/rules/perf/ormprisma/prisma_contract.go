package ormprisma

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/schema"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	contractPathPattern       = regexp.MustCompile("(?m)(?:^|[,{])\\s*contract\\s*:\\s*(?:\\{\\s*path\\s*:\\s*)?['\"`]([^'\"`]+\\.(?:ts|prisma))['\"`]")
	contractOutputPattern     = regexp.MustCompile("(?m)(?:^|[,{])\\s*output\\s*:\\s*['\"`]([^'\"`]+)['\"`]")
	contractModelPattern      = regexp.MustCompile(`^\s*(\w+)\s*:\s*model\s*\(`)
	contractCapabilityPattern = regexp.MustCompile(`(?m)^\s*(?:capabilities\s*\{\s*)?\+(postgres|sqlite)(?:[0-9]|Driver)`)
	configCapabilityPattern   = regexp.MustCompile(`\brequiredCapabilities\s*:\s*\[[^\]]*?\.\.\.(postgres|sqlite)(?:[0-9]|Driver)`)
)

func contractSourcePath(config string) string {
	if match := contractPathPattern.FindStringSubmatch(config); match != nil {
		return match[1]
	}
	return ""
}

func isPrismaContract(text string) bool {
	first, _, _ := strings.Cut(strings.TrimPrefix(text, "\uFEFF"), "\n")
	return strings.TrimSpace(first) == "// use prisma-8"
}

func defaultContractFiles(files vfs.FS, root string) []string {
	for _, name := range []string{"prisma/contract.prisma", "src/prisma/contract.prisma", "src/contract.prisma", "contract.prisma"} {
		file := tspath.CombinePaths(root, name)
		if files.FileExists(file) {
			if text, ok := files.ReadFile(file); !ok || isPrismaContract(text) {
				return []string{file}
			}
		}
	}
	return nil
}

func setContractDialect(contract *model.PrismaSchema, capability []string) {
	if capability == nil {
		return
	}
	dialect := capability[1]
	contract.Provider, contract.Dialect = &dialect, &dialect
	for _, table := range contract.Models.Values() {
		table.Dialect = dialect
	}
}

// Prisma 8 supplies a foreign key index unless an unconditional index already
// covers exactly those columns. The implicit index has no editable declaration.
func addRelationIndex(table *model.SchemaTable, fields []string) {
	if len(fields) == 0 {
		return
	}
	keys := make([]model.SchemaIndexKey, len(fields))
	for i, field := range fields {
		if !table.Columns.Has(field) {
			return
		}
		keys[i].Column = field
	}
	for _, index := range table.Indexes {
		if index.Predicate == "" && index.Method == "btree" && slices.EqualFunc(index.Keys, keys, func(left, right model.SchemaIndexKey) bool {
			return left.Column == right.Column
		}) {
			return
		}
	}
	table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{Keys: keys}))
}

// The emitted contract keeps API names in domain and physical indexes in storage.
// Resolve those references without importing or executing the TypeScript builder.
type emittedContract struct {
	FormatVersion        int
	TargetFamily, Target string
	Domain               struct {
		Namespaces map[string]struct {
			Models map[string]struct{ Storage contractMapping }
		}
	}
	Storage struct {
		Namespaces map[string]struct {
			Entries struct{ Table map[string]contractTable }
		}
	}
}

type contractMapping struct {
	NamespaceID, Table string
	Fields             map[string]struct{ Column string }
}

type contractIndex struct {
	Name, Type string
	Columns    []json.RawMessage
	Unique     bool
	Where      json.RawMessage
}

type contractTable struct {
	Columns          map[string]struct{ DataType string }
	PrimaryKey       contractIndex
	Indexes, Uniques []contractIndex
	ForeignKeys      []struct {
		Source, Target struct {
			Columns   []string
			TableName string
		}
	}
}

func contractConfig(files vfs.FS, root, source string) string {
	for _, name := range prismaConfigFiles {
		text, ok := files.ReadFile(tspath.CombinePaths(root, name))
		if ok && tspath.ResolvePath(root, contractSourcePath(text)) == source {
			return text
		}
	}
	return ""
}

func loadEmittedContract(files vfs.FS, root, source, text string) *model.PrismaSchema {
	path := tspath.CombinePaths(tspath.GetDirectoryPath(source), "contract.json")
	if match := contractOutputPattern.FindStringSubmatch(contractConfig(files, root, source)); match != nil {
		path = tspath.ResolvePath(root, match[1])
	}
	raw, ok := files.ReadFile(path)
	var emitted emittedContract
	if !ok || json.Unmarshal([]byte(strings.TrimPrefix(raw, "\uFEFF")), &emitted) != nil ||
		emitted.FormatVersion != 1 || emitted.TargetFamily != "sql" || (emitted.Target != "postgres" && emitted.Target != "sqlite") ||
		emitted.Domain.Namespaces == nil || emitted.Storage.Namespaces == nil {
		schema.ReportSchemaSkip(underInventory(files), path, "Could not load the emitted Prisma 8 SQL contract. Run prisma contract emit before checking its indexes.")
		return nil
	}
	lines := map[string]int{}
	lineNumber := 0
	for line := range strings.SplitSeq(text, "\n") {
		lineNumber++
		if match := contractModelPattern.FindStringSubmatch(line); match != nil {
			lines[match[1]] = lineNumber
		}
	}
	contract := parsePrismaSchema(nil)
	contract.Prisma8 = true
	contract.BuilderFile = source
	contract.Provider, contract.Dialect = &emitted.Target, &emitted.Target
	for _, namespace := range slices.Sorted(maps.Keys(emitted.Domain.Namespaces)) {
		models := emitted.Domain.Namespaces[namespace].Models
		for _, name := range slices.Sorted(maps.Keys(models)) {
			mapping := models[name].Storage
			tables := emitted.Storage.Namespaces[mapping.NamespaceID].Entries.Table
			if storage, ok := tables[mapping.Table]; ok {
				table := storage.modelTable(mapping, name, source, max(lines[name], 1))
				table.Dialect = emitted.Target
				contract.Models.Set(name, table)
			}
		}
	}
	return contract
}

func (storage contractTable) modelTable(mapping contractMapping, name, source string, line int) *model.SchemaTable {
	column := 1
	table := schema.CreateTable(schema.TableInit{Name: name, DbName: mapping.Table, File: source, Line: &line, Column: &column})
	table.Orm = model.SchemaOrmPrisma
	fields := make(map[string]string, len(mapping.Fields))
	for _, field := range slices.Sorted(maps.Keys(mapping.Fields)) {
		physical := mapping.Fields[field].Column
		fields[physical] = field
		table.Columns.Set(field, schema.CreateColumn(schema.ColumnInit{
			Name: field, DbName: physical, Type: storage.Columns[physical].DataType,
			File: source, Line: &line, Column: &column,
		}))
	}
	for _, foreign := range storage.ForeignKeys {
		for position, key := range foreign.Source.Columns {
			if local, ok := table.Columns.Get(fields[key]); ok && position < len(foreign.Target.Columns) {
				local.ForeignKey = &model.ColumnForeignKey{Table: foreign.Target.TableName, Column: foreign.Target.Columns[position], Position: &position}
			}
		}
	}
	add := func(index contractIndex, unique, primary bool) {
		if len(index.Columns) == 0 || len(index.Where) > 0 {
			return
		}
		keys := make([]model.SchemaIndexKey, len(index.Columns))
		for i, encoded := range index.Columns {
			var key struct{ Column, Direction string }
			if json.Unmarshal(encoded, &key.Column) != nil && json.Unmarshal(encoded, &key) != nil {
				return
			}
			if fields[key.Column] == "" {
				return
			}
			keys[i] = model.SchemaIndexKey{Column: fields[key.Column], Direction: key.Direction}
		}
		table.Indexes = append(table.Indexes, schema.CreateIndex(schema.IndexInit{
			Name: index.Name, Keys: keys, Unique: unique || index.Unique, Primary: primary, Method: index.Type,
			File: source, Line: &line,
		}))
	}
	add(storage.PrimaryKey, true, true)
	for _, index := range storage.Uniques {
		add(index, true, false)
	}
	for _, index := range storage.Indexes {
		add(index, false, false)
	}
	return table
}
