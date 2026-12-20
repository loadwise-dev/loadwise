package migrations

import (
	"path"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// The Drizzle, Knex and Sequelize configs of discover.ts, read with the TypeScript parser without executing them.

var (
	drizzleConfigs   = []string{"drizzle.config.ts", "drizzle.config.js", "drizzle.config.mjs", "drizzle.config.cjs"}
	knexConfigs      = []string{"knexfile.ts", "knexfile.js", "knexfile.mjs", "knexfile.cjs"}
	javascriptConfig = jsre.MustCompile(`\.[cm]?js$`, "")
)

// readConfigStrings returns the string values of the named properties of object literals in a config module, in
// source order. An unreadable file has none.
func readConfigStrings(fileSystem vfs.FS, file string, propertyNames ...string) (map[string][]string, error) {
	values := map[string][]string{}
	text, ok := fileSystem.ReadFile(file)
	if !ok {
		return values, nil
	}
	if !utf8.ValidString(text) {
		return nil, rule.Unsupported("migration config %s is not valid UTF-8", file)
	}
	// ts.createSourceFile picks the script kind from the extension: TypeScript for .sequelizerc.
	scriptKind := core.ScriptKindTS
	if javascriptConfig.Test(file) {
		scriptKind = core.ScriptKindJS
	}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindPropertyAssignment {
			name := node.Name()
			if name.Kind == ast.KindIdentifier || name.Kind == ast.KindStringLiteral {
				for _, wanted := range propertyNames {
					if name.Text() != wanted {
						continue
					}
					if parts := collectConfigStrings(node.Initializer()); len(parts) > 0 {
						values[wanted] = append(values[wanted], strings.Join(parts, "/"))
					}
				}
			}
		}
		forEachChild(node, visit)
	}
	visit(parseModule(file, text, scriptKind).AsNode())
	return values, nil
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

func drizzleGroups(fileSystem vfs.FS, root string) ([]migrationGroup, error) {
	for _, name := range drizzleConfigs {
		config := path.Join(root, name)
		if !pathExists(fileSystem, config) {
			continue
		}
		values, err := readConfigStrings(fileSystem, config, "out", "dialect", "driver")
		if err != nil {
			return nil, err
		}
		dialectName, found := firstConfigString(values, "dialect")
		if !found {
			dialectName, _ = firstConfigString(values, "driver")
		}
		out, found := firstConfigString(values, "out")
		if !found {
			out = "drizzle"
		}
		group := migrationGroup{framework: "drizzle", directory: resolvePath(root, out), provider: dialectName, dialect: normalizeDialect(dialectName), files: []string{}}
		if !fileSystem.DirectoryExists(group.directory) {
			return []migrationGroup{group}, nil
		}
		for _, entry := range migrationEntries(fileSystem, group.directory) {
			if entry.isFile && strings.HasSuffix(strings.ToLower(entry.name), ".sql") {
				group.files = append(group.files, path.Join(group.directory, entry.name))
			}
		}
		return []migrationGroup{group}, nil
	}
	return nil, nil
}

func configuredDirectories(fileSystem vfs.FS, root string) ([]string, error) {
	directories := []string{}
	for _, name := range knexConfigs {
		values, err := readConfigStrings(fileSystem, path.Join(root, name), "directory")
		if err != nil {
			return nil, err
		}
		for _, directory := range values["directory"] {
			directories = append(directories, resolvePath(root, directory))
		}
	}
	sequelize, err := readConfigStrings(fileSystem, path.Join(root, ".sequelizerc"), "migrations-path")
	if err != nil {
		return nil, err
	}
	for _, directory := range sequelize["migrations-path"] {
		directories = append(directories, resolvePath(root, directory))
	}
	existing := []string{}
	for _, directory := range directories {
		if fileSystem.DirectoryExists(directory) {
			existing = append(existing, directory)
		}
	}
	return existing, nil
}
