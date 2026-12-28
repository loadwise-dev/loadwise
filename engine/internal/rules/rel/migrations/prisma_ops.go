package migrations

import (
	"encoding/json"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func isPrismaPlan(file string) bool {
	app := path.Dir(path.Dir(file))
	return path.Base(file) == "ops.json" && path.Base(app) == "app" && path.Base(path.Dir(app)) == "migrations"
}

// A finding can point to migration.ts. Selecting that file checks only its
// executable plan, without adding the whole migration directory to the scope.
func selectedMigrationPath(fileSystem vfs.FS, selected string) string {
	if path.Base(selected) != "migration.ts" {
		return selected
	}
	directory := path.Dir(selected)
	plan := path.Join(directory, "ops.json")
	if !isPrismaPlan(plan) || !fileSystem.FileExists(selected) || !fileSystem.FileExists(plan) {
		return selected
	}
	resolved := fileSystem.Realpath(directory)
	if path.Dir(fileSystem.Realpath(selected)) != resolved || path.Dir(fileSystem.Realpath(plan)) != resolved {
		return selected
	}
	return plan
}

type prismaPlan struct {
	sourceText        string
	sourceDisplayPath string
	statements        []prismaStatement
}

type prismaStatement struct {
	file     string
	position sourcePosition
	sql      string
}

func prismaString(object *ast.Node, name string) string {
	value := propertyInitializer(object, name)
	if value != nil && value.Kind == ast.KindStringLiteral {
		return value.Text()
	}
	return ""
}

// Only the execute list changes the database. Keep the entire plan as one unit
// so that statements on tables created by an earlier operation share context.
func (migration *LoadedMigration) loadPrismaPlan(fileSystem vfs.FS, readPath, root string) error {
	invalid := func(reason string) error {
		return &CLIError{Message: "Invalid Prisma 8 migration " + migration.DisplayPath + ": " + reason}
	}
	text := strings.TrimPrefix(migration.Text, "\uFEFF")
	if !json.Valid([]byte(text)) {
		return invalid("expected JSON")
	}
	source := codeSource{file: parseModule(migration.Path, text, core.ScriptKindJSON)}
	statements := source.file.Statements.Nodes
	if len(statements) != 1 || statements[0].Kind != ast.KindExpressionStatement || statements[0].Expression().Kind != ast.KindArrayLiteralExpression {
		return invalid("expected an array of operations")
	}
	plan := &prismaPlan{}
	migration.plan = plan
	calls := migration.prismaSourceCalls(fileSystem, readPath, root)
	explicitDialect := migration.Dialect != ""
	for _, operation := range statements[0].Expression().Elements() {
		execute := propertyInitializer(operation, "execute")
		if execute == nil || execute.Kind != ast.KindArrayLiteralExpression {
			return invalid("expected an execute array")
		}
		target := prismaString(propertyInitializer(operation, "target"), "id")
		if !explicitDialect && target != "" {
			dialect := normalizeDialect(target)
			if dialect == "" || migration.Dialect != "" && migration.Dialect != dialect {
				return invalid("unrecognized or conflicting database targets, specify --dialect")
			}
			migration.Dialect = dialect
		}
		call := calls[prismaString(operation, "id")]
		for _, step := range execute.Elements() {
			sql := propertyInitializer(step, "sql")
			if sql == nil || sql.Kind != ast.KindStringLiteral {
				return invalid("expected SQL text in execute[].sql")
			}
			statement := prismaStatement{sql: sql.Text(), file: migration.DisplayPath, position: source.positionOf(sql)}
			if call.line > 0 {
				statement.file, statement.position = plan.sourceDisplayPath, call
			}
			plan.statements = append(plan.statements, statement)
		}
	}
	if migration.Dialect == "" && len(plan.statements) > 0 {
		return invalid("unknown database target, specify --dialect")
	}
	return nil
}

func (migration *LoadedMigration) prismaSourceCalls(fileSystem vfs.FS, readPath, root string) map[string]sourcePosition {
	companion := path.Join(path.Dir(migration.Path), "migration.ts")
	content, ok := readPlanCompanion(fileSystem, readPath, companion)
	if !ok {
		return nil
	}
	migration.SourcePath = companion
	migration.plan.sourceText = content
	migration.plan.sourceDisplayPath = migrationDisplayPath(companion, root)
	return prismaCalls(companion, content)
}

func readPlanCompanion(fileSystem vfs.FS, readPath, companion string) (string, bool) {
	if !fileSystem.FileExists(companion) {
		return "", false
	}
	resolved := fileSystem.Realpath(companion)
	if path.Dir(resolved) != path.Dir(readPath) {
		return "", false
	}
	return readText(fileSystem, resolved)
}

func prismaMinute(migration LoadedMigration) string {
	if migration.plan == nil {
		return ""
	}
	directory := path.Dir(migration.Path)
	stamp, _, found := strings.Cut(path.Base(directory), "_")
	if !found {
		return ""
	}
	if _, err := time.Parse("20060102T1504", stamp); err != nil {
		return ""
	}
	return path.Join(path.Dir(directory), stamp)
}

// Prisma's folder names only resolve to a minute. Consult metadata for
// adjacent ties within one history, preserving the fallback order otherwise.
func orderPrismaPlans(fileSystem vfs.FS, migrations []LoadedMigration) {
	for start := 0; start < len(migrations); {
		minute := prismaMinute(migrations[start])
		end := start + 1
		for minute != "" && end < len(migrations) && prismaMinute(migrations[end]) == minute {
			end++
		}
		if end-start > 1 {
			orderPrismaMinute(fileSystem, migrations[start:end])
		}
		start = end
	}
}

func orderPrismaMinute(fileSystem vfs.FS, plans []LoadedMigration) {
	created := make(map[string]time.Time, len(plans))
	for _, migration := range plans {
		companion := path.Join(path.Dir(migration.Path), "migration.json")
		content, ok := readPlanCompanion(fileSystem, fileSystem.Realpath(migration.Path), companion)
		var metadata struct {
			CreatedAt time.Time `json:"createdAt"`
		}
		if !ok || json.Unmarshal([]byte(content), &metadata) != nil || metadata.CreatedAt.IsZero() {
			return
		}
		created[migration.Path] = metadata.CreatedAt
	}
	slices.SortStableFunc(plans, func(left, right LoadedMigration) int {
		return created[left.Path].Compare(created[right.Path])
	})
}

func (plan *prismaPlan) extract(dialect string) (sqlExtraction, error) {
	var combined sqlExtraction
	for _, statement := range plan.statements {
		result, err := extractMappedSQLText(statement.sql, dialect, statement.file, func(int) sourcePosition { return statement.position })
		if err != nil {
			return sqlExtraction{}, err
		}
		combined.operations = append(combined.operations, result.operations...)
		combined.statementCount += result.statementCount
	}
	return combined, nil
}

// Generated IDs name the affected object. Never infer a source location from
// list order, since editing migration.ts can reorder or remove operations.
func prismaCalls(file, content string) map[string]sourcePosition {
	source := codeSource{file: parseMigrationModule(file, content)}
	calls := map[string]sourcePosition{}
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindCallExpression {
			if id := prismaCallID(node); id != "" {
				if _, duplicate := calls[id]; duplicate {
					calls[id] = sourcePosition{}
				} else {
					calls[id] = source.positionOf(node)
				}
			}
		}
		forEachChild(node, visit)
	}
	visit(source.file.AsNode())
	return calls
}

func prismaCallID(call *ast.Node) string {
	parts := calleeParts(call)
	if parts == nil || parts.receiver.Kind != ast.KindThisKeyword {
		return ""
	}
	args := firstArgument(call)
	table := prismaString(args, "table")
	switch parts.method {
	case "createSchema", "dropSchema":
		return "schema." + prismaString(args, "schema")
	case "createTable", "dropTable":
		return "table." + table
	case "createIndex", "dropIndex":
		return "index." + table + "." + prismaString(args, "index")
	case "addColumn", "addColumnWithTemporaryDefault", "dropColumn", "alterColumn":
		return "column." + table + "." + prismaString(args, "column")
	case "addUnique", "dropUnique":
		return "unique." + table + "." + prismaString(args, "constraint")
	case "addForeignKey", "dropForeignKey":
		return "foreignKey." + table + "." + prismaString(propertyInitializer(args, "foreignKey"), "name")
	}
	return ""
}
