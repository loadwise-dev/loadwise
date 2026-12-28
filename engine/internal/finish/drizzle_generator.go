package finish

import (
	"encoding/json"
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type drizzleGenerator struct {
	dialect, schema, out string
	directory            bool
	exports              map[string]bool
}

func (generator drizzleGenerator) includes(file string) bool {
	return generator.schema == file || generator.directory && path.Dir(file) == generator.schema || generator.exports[file]
}

// Only follow a single, static generation command. Two databases in one package
// may share table and index names, even when their migrations are unrelated.
func (e *Env) drizzleCommand(root string) ([]string, bool) {
	var manifest struct{ Scripts map[string]string }
	text, ok := e.FS.ReadFile(path.Join(root, "package.json"))
	if !ok || json.Unmarshal([]byte(text), &manifest) != nil {
		return nil, false
	}
	var command []string
	for _, script := range manifest.Scripts {
		if !strings.Contains(script, "drizzle-kit") || !strings.Contains(script, "generate") {
			continue
		}
		fields := strings.Fields(script)
		if fields[0] == "bunx" || fields[0] == "npx" {
			fields = fields[1:]
		}
		if command != nil || len(fields) < 2 || fields[0] != "drizzle-kit" || fields[1] != "generate" || strings.Count(script, "drizzle-kit") != 1 {
			return nil, false
		}
		// A follow-up command may prune old metadata after generation.
		if len(fields) > 3 && fields[2] == "&&" {
			fields = fields[:2]
		}
		command = fields
	}
	for _, name := range e.FS.GetAccessibleEntries(root).Files {
		if strings.HasPrefix(name, "drizzle") && strings.Contains(name, ".config.") && name != "drizzle.config.ts" {
			return nil, false
		}
	}
	return command, true
}

func (e *Env) drizzleGenerator(owner string) drizzleGenerator {
	root := owner
	command, ok := e.drizzleCommand(root)
	if !ok {
		return drizzleGenerator{}
	}
	if command == nil {
		// Only the nearest parent package can supply a missing generator. A
		// package-local config or repository boundary makes ownership unclear.
		if e.exists(path.Join(root, "drizzle.config.ts")) || e.exists(path.Join(root, ".git")) || path.Dir(root) == root {
			return drizzleGenerator{}
		}
		root = e.Path.ToPosix(e.FindProjectRoot(path.Dir(root)))
		command, ok = e.drizzleCommand(root)
		if !ok {
			return drizzleGenerator{}
		}
	}
	var generator drizzleGenerator
	switch {
	case len(command) == 2:
		generator = e.drizzleConfig(path.Join(root, "drizzle.config.ts"))
	case root == owner && len(command) == 8 && command[2] == "--dialect" && command[4] == "--schema" && command[6] == "--out":
		generator = drizzleGenerator{dialect: command[3], schema: command[5], out: command[7]}
	}
	if generator.dialect == "postgresql" {
		generator.dialect = "postgres"
	}
	for _, relative := range []string{generator.schema, generator.out} {
		if !strings.HasPrefix(relative, "./") || strings.Contains(relative, "..") || strings.ContainsAny(relative, "*?:\\") {
			return drizzleGenerator{}
		}
	}
	generator.schema = path.Join(root, generator.schema)
	generator.out = path.Join(root, generator.out)
	if root != owner && (!strings.HasPrefix(generator.schema, owner+"/") || !strings.HasPrefix(generator.out, owner+"/")) {
		return drizzleGenerator{}
	}
	generator.directory = e.FS.DirectoryExists(generator.schema)
	if !generator.directory {
		generator.exports = e.drizzleExports(generator.schema)
	}
	return generator
}

func importsDefineConfig(statement *ast.Node) bool {
	declaration := statement.AsImportDeclaration()
	if !ast.IsStringLiteral(declaration.ModuleSpecifier) || declaration.ModuleSpecifier.Text() != "drizzle-kit" || declaration.ImportClause == nil || declaration.ImportClause.IsTypeOnly() {
		return false
	}
	names := declaration.ImportClause.AsImportClause().NamedBindings
	if names == nil || !ast.IsNamedImports(names) {
		return false
	}
	for _, item := range names.AsNamedImports().Elements.Nodes {
		if !item.IsTypeOnly() && item.PropertyNameOrName().Text() == "defineConfig" && item.Name().Text() == "defineConfig" {
			return true
		}
	}
	return false
}

func (e *Env) drizzleConfig(file string) drizzleGenerator {
	text, ok := e.FS.ReadFile(file)
	if !ok {
		return drizzleGenerator{}
	}
	source := sitefix.Parse(file, text, core.ScriptKindTS)
	defined := false
	for _, statement := range source.Statements.Nodes {
		if ast.IsImportDeclaration(statement) {
			defined = defined || importsDefineConfig(statement)
			continue
		}
		if !ast.IsExportAssignment(statement) {
			continue
		}
		value := statement.AsExportAssignment().Expression
		if ast.IsSatisfiesExpression(value) {
			value = value.Expression()
		}
		if defined && ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) && value.Expression().Text() == "defineConfig" && len(tsx.Arguments(value)) == 1 {
			value = tsx.Arguments(value)[0]
		}
		if !ast.IsObjectLiteralExpression(value) || len(source.Diagnostics()) != 0 {
			return drizzleGenerator{}
		}
		fields := map[string]string{}
		for _, property := range value.Properties() {
			name, known := perfanalysis.PropertyName(property)
			_, duplicate := fields[name]
			if !known || !ast.IsPropertyAssignment(property) || duplicate || name == "tablesFilter" || name == "schemaFilter" || name == "casing" {
				return drizzleGenerator{}
			}
			fields[name], _ = perfanalysis.StringValue(property.Initializer())
		}
		return drizzleGenerator{dialect: fields["dialect"], schema: fields["schema"], out: fields["out"]}
	}
	return drizzleGenerator{}
}

// Some packages point to an entry file which re-exports individual schema files.
func (e *Env) drizzleExports(file string) map[string]bool {
	text, ok := e.FS.ReadFile(file)
	if !ok || !strings.Contains(text, "export *") {
		return nil
	}
	source := sitefix.Parse(file, text, core.ScriptKindTS)
	if len(source.Diagnostics()) != 0 {
		return nil
	}
	exports := map[string]bool{}
	for _, statement := range source.Statements.Nodes {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		export := statement.AsExportDeclaration()
		if export.ExportClause != nil || export.IsTypeOnly || export.ModuleSpecifier == nil || !ast.IsStringLiteral(export.ModuleSpecifier) {
			continue
		}
		module := export.ModuleSpecifier.Text()
		if path.Dir(module) != "." || !strings.HasPrefix(module, "./") {
			continue
		}
		target := path.Join(path.Dir(file), module)
		if strings.HasSuffix(target, ".js") && !e.FS.FileExists(target) {
			target = strings.TrimSuffix(target, ".js") + ".ts"
		}
		exports[target] = true
	}
	return exports
}
