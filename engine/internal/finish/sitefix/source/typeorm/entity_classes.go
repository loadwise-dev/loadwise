package typeorm

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintinputs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/module"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/wrapvfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const maxClassHops = 6

// classSource is a class and the file that declares it.
type classSource struct {
	class *ast.Node
	file  *sitefix.File
}

type resolutionHost struct {
	fileSystem vfs.FS
	folder     string
}

func (host resolutionHost) FS() vfs.FS                  { return host.fileSystem }
func (host resolutionHost) GetCurrentDirectory() string { return host.folder }

// entityClasses finds entity classes for one fix; resolvers are kept per tsconfig.json ("" for none).
type entityClasses struct {
	load      sitefix.Loader
	resolvers map[string]*module.Resolver
}

func newEntityClasses(load sitefix.Loader) *entityClasses {
	return &entityClasses{load: load, resolvers: map[string]*module.Resolver{}}
}

func findConfigFile(fileSystem vfs.FS, folder string) string {
	for {
		config := tspath.CombinePaths(folder, "tsconfig.json")
		if fileSystem.FileExists(config) {
			return config
		}
		parent := tspath.GetDirectoryPath(folder)
		if parent == folder {
			return ""
		}
		folder = parent
	}
}

func (classes *entityClasses) resolverFor(fileName string) *module.Resolver {
	fileSystem := observed.FS()
	folder := tspath.GetDirectoryPath(fileName)
	config := findConfigFile(fileSystem, folder)
	if known := classes.resolvers[config]; known != nil {
		return known
	}
	options := &core.CompilerOptions{}
	if config != "" {
		folder = tspath.GetDirectoryPath(config)
		// Only the options matter (paths, baseUrl), so the include globs are not expanded.
		listsNothing := wrapvfs.Wrap(fileSystem, wrapvfs.Replacements{
			GetAccessibleEntries: func(string) vfs.Entries { return vfs.Entries{} },
		})
		parsed, _ := tsoptions.GetParsedCommandLineOfConfigFile(config, nil, nil, resolutionHost{listsNothing, folder}, nil)
		if parsed != nil {
			options = maintinputs.ResolverOptions(parsed.CompilerOptions())
		}
	}
	resolver := module.NewResolver(resolutionHost{fileSystem, folder}, options, "", "")
	classes.resolvers[config] = resolver
	return resolver
}

func (classes *entityClasses) resolvedFile(specifier string, from *sitefix.File) *sitefix.File {
	if classes.load == nil {
		return nil
	}
	fileName := tspath.NormalizePath(from.Absolute)
	resolved, _ := classes.resolverFor(fileName).ResolveModuleName(specifier, fileName, core.ResolutionModeNone, nil)
	if !resolved.IsResolved() || resolved.IsExternalLibraryImport || strings.HasSuffix(resolved.ResolvedFileName, ".d.ts") {
		return nil
	}
	return classes.load.Load(resolved.ResolvedFileName)
}

func declaredClass(file *sitefix.File, className string) *classSource {
	for _, statement := range tsx.Statements(file.Source.AsNode()) {
		if ast.IsClassDeclaration(statement) && statement.Name() != nil && statement.Name().Text() == className {
			return &classSource{class: statement, file: file}
		}
	}
	return nil
}

// specifierNamed is the import or export specifier that binds name, with the name it has in the other module.
func specifierNamed(elements []*ast.Node, name string) (string, bool) {
	for _, element := range elements {
		if element.Name().Text() != name {
			continue
		}
		if propertyName := element.PropertyName(); propertyName != nil {
			return propertyName.Text(), true
		}
		return name, true
	}
	return "", false
}

// exportedClass is the class className declared in or re-exported by file.
func (classes *entityClasses) exportedClass(file *sitefix.File, className string, hops int) *classSource {
	if hops <= 0 || file == nil || file.Source == nil {
		return nil
	}
	if declared := declaredClass(file, className); declared != nil {
		return declared
	}
	for _, statement := range tsx.Statements(file.Source.AsNode()) {
		if !ast.IsExportDeclaration(statement) {
			continue
		}
		export := statement.AsExportDeclaration()
		if export.ModuleSpecifier == nil || !ast.IsStringLiteral(export.ModuleSpecifier) {
			continue
		}
		exportedName := className
		if export.ExportClause != nil {
			if !ast.IsNamedExports(export.ExportClause) {
				continue
			}
			name, found := specifierNamed(export.ExportClause.AsNamedExports().Elements.Nodes, className)
			if !found {
				continue
			}
			exportedName = name
		}
		if found := classes.exportedClass(classes.resolvedFile(export.ModuleSpecifier.Text(), file), exportedName, hops-1); found != nil {
			return found
		}
	}
	return nil
}

// classNamed is the class a name refers to in file: declared there, or imported by name.
func (classes *entityClasses) classNamed(file *sitefix.File, className string, hops int) *classSource {
	if declared := declaredClass(file, className); declared != nil {
		return declared
	}
	for _, statement := range tsx.Statements(file.Source.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if !ast.IsStringLiteral(declaration.ModuleSpecifier) || declaration.ImportClause == nil {
			continue
		}
		bindings := declaration.ImportClause.AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		if importedName, found := specifierNamed(bindings.AsNamedImports().Elements.Nodes, className); found {
			return classes.exportedClass(classes.resolvedFile(declaration.ModuleSpecifier.Text(), file), importedName, hops)
		}
	}
	return nil
}

func decoratorAliases(file *sitefix.File) map[string]string {
	aliases := make(map[string]string)
	for _, statement := range tsx.Statements(file.Source.AsNode()) {
		if !ast.IsImportDeclaration(statement) || statement.ImportClause() == nil {
			continue
		}
		bindings := statement.ImportClause().AsImportClause().NamedBindings
		if bindings == nil || !ast.IsNamedImports(bindings) {
			continue
		}
		for _, specifier := range bindings.AsNamedImports().Elements.Nodes {
			if original := specifier.PropertyName(); original != nil {
				aliases[specifier.Name().Text()] = original.Text()
			}
		}
	}
	return aliases
}

// Both @Column(options) and @Column(type, options) can declare a primary key.
// Unknown options could also make a second column part of the key.
func columnMayBePrimary(call *ast.Node) bool {
	for _, argument := range call.Arguments() {
		options := tsx.Unreparse(argument)
		if ast.IsStringLiteralLike(options) {
			continue
		}
		if !ast.IsObjectLiteralExpression(options) {
			return true
		}
		for _, property := range options.AsObjectLiteralExpression().Properties.Nodes {
			if !ast.IsPropertyAssignment(property) {
				return true
			}
			key, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
			if !known || (key == "primary" && property.Initializer().Kind != ast.KindFalseKeyword) {
				return true
			}
		}
	}
	return false
}

// updateByID checks the entity and its bases for a soft-delete column and
// primary keys that contradict the assumption that id alone selects one row.
func (classes *entityClasses) updateByID(file *sitefix.File, className string) (deleteColumn string, ok bool) {
	for hops := maxClassHops; hops > 0; hops-- {
		found := classes.classNamed(file, className, hops)
		if found == nil {
			return "", false
		}
		aliases := decoratorAliases(found.file)
		for _, member := range found.class.Members() {
			if !ast.IsPropertyDeclaration(member) {
				continue
			}
			primary, deleted := columnDecorators(member, aliases)
			if primary &&
				(!ast.IsIdentifier(member.Name()) || member.Name().Text() != uniqueKey) {
				return "", false
			}
			if !deleted {
				continue
			}
			if !ast.IsIdentifier(member.Name()) || deleteColumn != "" {
				return "", false
			}
			deleteColumn = member.Name().Text()
		}
		base := ast.GetExtendsHeritageClauseElement(found.class)
		if base == nil {
			return deleteColumn, true
		}
		if !ast.IsIdentifier(base.Expression()) {
			return "", false
		}
		file, className = found.file, base.Expression().Text()
	}
	return "", false
}
