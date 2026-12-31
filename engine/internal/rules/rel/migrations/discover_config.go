package migrations

import (
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The Drizzle, Knex and Sequelize configs, read with the TypeScript parser without executing them.

var (
	drizzleConfigs   = []string{"drizzle.config.ts", "drizzle.config.js", "drizzle.config.mjs", "drizzle.config.cjs", "drizzle.config.json"}
	knexConfigs      = []string{"knexfile.ts", "knexfile.js", "knexfile.mjs", "knexfile.cjs"}
	javascriptConfig = jsre.MustCompile(`\.[cm]?js$`, "")
)

// readConfigStrings returns the string values of the named properties of object literals in a config module, in
// source order. An unreadable file has none.
func readConfigStrings(fileSystem vfs.FS, file string, propertyNames ...string) map[string][]string {
	values := map[string][]string{}
	text, ok := readText(fileSystem, file)
	if !ok {
		return values
	}
	// ts.createSourceFile picks the script kind from the extension: TypeScript for .sequelizerc.
	scriptKind := core.ScriptKindTS
	if javascriptConfig.Test(file) {
		scriptKind = core.ScriptKindJS
	}
	if strings.HasSuffix(file, ".json") {
		// A bare object would parse as a block statement.
		text = "(" + strings.TrimPrefix(text, "\uFEFF") + ")"
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindPropertyAssignment {
			recordConfigProperty(values, node, propertyNames)
		}
		forEachChild(node, visit)
	}
	visit(parseModule(file, text, scriptKind).AsNode())
	return values
}

// recordConfigProperty adds the property's strings to values when it is one of the wanted names.
func recordConfigProperty(values map[string][]string, property *ast.Node, propertyNames []string) {
	name := property.Name()
	if name.Kind != ast.KindIdentifier && name.Kind != ast.KindStringLiteral {
		return
	}
	for _, wanted := range propertyNames {
		if name.Text() != wanted {
			continue
		}
		if parts := collectConfigStrings(property.Initializer()); len(parts) > 0 {
			values[wanted] = append(values[wanted], strings.Join(parts, "/"))
		}
	}
}

// collectConfigStrings reads `'dir'` or `path.resolve(import.meta.dirname, 'db', 'migrations')`: the literal parts in
// order.
func collectConfigStrings(node *ast.Node) []string {
	switch node.Kind {
	case ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral:
		return []string{node.Text()}
	case ast.KindCallExpression:
		parts := []string{}
		for _, argument := range node.Arguments() {
			parts = append(parts, collectConfigStrings(argument)...)
		}
		return parts
	}
	return nil
}

func firstConfigString(values map[string][]string, name string) (string, bool) {
	if found := values[name]; len(found) > 0 {
		return found[0], true
	}
	return "", false
}

func drizzleConfig(fileSystem vfs.FS, root string) *migrationGroup {
	for _, name := range drizzleConfigs {
		config := path.Join(root, name)
		if !pathExists(fileSystem, config) {
			continue
		}
		values := readConfigStrings(fileSystem, config, "out", "dialect", "driver")
		dialectName, found := firstConfigString(values, "dialect")
		if !found {
			dialectName, _ = firstConfigString(values, "driver")
		}
		out, found := firstConfigString(values, "out")
		if !found {
			out = "drizzle"
		}
		return &migrationGroup{framework: "drizzle", directory: resolvePath(root, out), provider: dialectName, dialect: normalizeDialect(dialectName)}
	}
	return nil
}

func drizzleGroups(fileSystem vfs.FS, root string) []migrationGroup {
	group := drizzleConfig(fileSystem, root)
	if group == nil {
		return nil
	}
	if fileSystem.DirectoryExists(group.directory) {
		entries := migrationEntries(fileSystem, group.directory)
		group.files = nestedMigrationFiles(fileSystem, group.directory, entries)
		for _, entry := range entries {
			if entry.isFile && strings.HasSuffix(strings.ToLower(entry.name), ".sql") {
				group.files = append(group.files, path.Join(group.directory, entry.name))
			}
		}
	}
	return []migrationGroup{*group}
}

func configuredDirectories(fileSystem vfs.FS, root string) []string {
	directories := []string{}
	for _, name := range knexConfigs {
		values := readConfigStrings(fileSystem, path.Join(root, name), "directory")
		for _, directory := range values["directory"] {
			directories = append(directories, resolvePath(root, directory))
		}
	}
	sequelize := readConfigStrings(fileSystem, path.Join(root, ".sequelizerc"), "migrations-path")
	for _, directory := range sequelize["migrations-path"] {
		directories = append(directories, resolvePath(root, directory))
	}
	existing := []string{}
	for _, directory := range directories {
		if fileSystem.DirectoryExists(directory) {
			existing = append(existing, directory)
		}
	}
	return existing
}
