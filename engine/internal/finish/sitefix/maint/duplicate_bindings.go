package maint

import (
	"context"
	"strconv"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Where each name a copy reads comes from, through a checker over the copies' own files.

var (
	sourceExtension = jsre.MustCompile(`\.[cm]?[jt]sx?$`, "i")
	trailingIndex   = jsre.MustCompile(`[\\/]index$`, "")
)

var permittedHelperGlobals = map[string]bool{"Array": true, "JSON": true, "undefined": true}

func isValueReference(identifier *ast.Node) bool {
	owner := parent(identifier)
	switch {
	case owner == nil:
		return true
	case ast.IsPropertyAccessExpression(owner) && owner.Name() == identifier:
		return false
	case ast.IsBindingElement(owner) && owner.PropertyName() == identifier:
		return false
	case (ast.IsLabeledStatement(owner) || ast.IsBreakOrContinueStatement(owner)) && owner.Label() == identifier:
		return false
	case ast.IsJsxAttribute(owner):
		return false
	}
	keyed := ast.IsPropertyAssignment(owner) || ast.IsMethodDeclaration(owner) || ast.IsPropertyDeclaration(owner) ||
		ast.IsGetAccessorDeclaration(owner) || ast.IsSetAccessorDeclaration(owner)
	return !(keyed && owner.Name() == identifier)
}

// runtimeIdentifiers are the identifiers read at run time, in syntax order.
func runtimeIdentifiers(fn *ast.Node) []*ast.Node {
	var identifiers []*ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsTypeNode(node) {
			return
		}
		if ast.IsIdentifier(node) && isValueReference(node) {
			identifiers = append(identifiers, node)
		}
		forEachChild(node, visit)
	}
	for _, parameter := range functionParameters(fn) {
		visit(parameter)
	}
	visit(fn.Body())
	return identifiers
}

func functionParameters(fn *ast.Node) []*ast.Node { return tsx.Parameters(fn) }

// resolve is path.resolve of absolute paths, which needs no working directory.
func (r *run) resolve(segments ...string) string { return r.paths().Resolve("", segments...) }

func stripExtension(file string) string {
	empty := func(*jsre.Match) string { return "" }
	return trailingIndex.Replace(sourceExtension.Replace(file, empty), empty)
}

func (r *run) moduleKey(fromFile string, specifier string) string {
	if len(specifier) == 0 || specifier[0] != '.' {
		return specifier
	}
	paths := r.paths()
	return stripExtension(paths.Resolve("", paths.Dirname(fromFile), specifier))
}

// importedBinding is the module and exported name an import binding stands for; "" (undefined) for any other
// declaration. fileName is the declaration's sourceFile.fileName.
func (r *run) importedBinding(declaration *ast.Node, fileName string) string {
	var name string
	var clause *ast.Node
	switch {
	case ast.IsImportSpecifier(declaration):
		specifier := declaration.AsImportSpecifier()
		name = specifier.Name().Text()
		if specifier.PropertyName != nil {
			name = specifier.PropertyName.Text()
		}
		clause = parent(parent(declaration))
	case ast.IsImportClause(declaration):
		name = "default"
		clause = declaration
	case ast.IsNamespaceImport(declaration):
		name = "*"
		clause = parent(declaration)
	default:
		return ""
	}
	importDeclaration := parent(clause)
	if importDeclaration == nil || !ast.IsImportDeclaration(importDeclaration) {
		return ""
	}
	specifier := importDeclaration.AsImportDeclaration().ModuleSpecifier
	if !ast.IsStringLiteral(specifier) {
		return ""
	}
	return r.moduleKey(fileName, specifier.Text()) + "#" + name
}

// symbolDeclaration is symbol?.declarations?.[0] of the name, through the shorthand value for `{ name }`.
func symbolDeclaration(typeChecker *checker.Checker, identifier *ast.Node) *ast.Node {
	owner := parent(identifier)
	var symbol *ast.Symbol
	if owner != nil && ast.IsShorthandPropertyAssignment(owner) && owner.Name() == identifier {
		symbol = typeChecker.GetShorthandAssignmentValueSymbol(owner)
	} else {
		symbol = typeChecker.GetSymbolAtLocation(identifier)
	}
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	return symbol.Declarations[0]
}

// bindings is where each runtime name of the site's function comes from: a global, a local declaration (by position
// in the function), an import (by module and exported name) or a declaration elsewhere in the same file. "" stands
// for undefined: a declaration in another file.
func (r *run) bindings(typeChecker *checker.Checker, site *duplicateSite) []string {
	fn := site.fn
	order := map[*ast.Node]int{}
	var number func(node *ast.Node)
	number = func(node *ast.Node) {
		order[node] = len(order)
		forEachChild(node, number)
	}
	for _, parameter := range functionParameters(fn) {
		number(parameter)
	}
	number(fn.Body())
	identifiers := runtimeIdentifiers(fn)
	result := make([]string, len(identifiers))
	for index, identifier := range identifiers {
		declaration := symbolDeclaration(typeChecker, identifier)
		switch {
		case declaration == nil:
			result[index] = "global:" + identifier.Text()
		case sourceOf(declaration) != site.source:
			result[index] = ""
		default:
			if position, ok := order[declaration]; ok {
				result[index] = "local:" + strconv.Itoa(position)
			} else if imported := r.importedBinding(declaration, site.fileName()); imported != "" {
				result[index] = "import:" + imported
			} else {
				result[index] = "file:" + stripExtension(r.resolve(site.fileName())) + "#" + identifier.Text()
			}
		}
	}
	return result
}

// checkerFor is a checker over just the sites' files: no library, imports unresolved.
func (r *run) checkerFor(sites []*duplicateSite) *checker.Checker {
	var sources []*ast.SourceFile
	seen := map[string]bool{}
	for _, site := range sites {
		key := r.resolve(site.fileName())
		if !seen[key] {
			seen[key] = true
			sources = append(sources, site.source)
		}
	}
	options := &core.CompilerOptions{
		NoLib:     core.TSTrue,
		NoResolve: core.TSTrue,
		AllowJs:   core.TSTrue,
		NoEmit:    core.TSTrue,
		Types:     []string{},
		Checkers:  new(1),
	}
	typeChecker, _ := newSharedProgram(sources, r.textBytes, options).GetTypeChecker(context.Background())
	return typeChecker
}

// textBytes is the text of a scanned file as the bytes a program's file system serves, copied once: every duplicate
// finding makes a program over its files, and a copy for each is the size of the file times its findings.
func (r *run) textBytes(source *ast.SourceFile) []byte {
	state := r.fileState(source)
	state.textOnce.Do(func() { state.text = []byte(source.Text()) })
	return state.text
}

// copiedText is the text of a file that is not kept for the run.
func copiedText(source *ast.SourceFile) []byte { return []byte(source.Text()) }

// newSharedProgram is a program whose roots are the files, which share their syntax trees with the scan, plus the
// bundled library files. textOf is the text its file system serves for a file; the file system only reads it.
func newSharedProgram(sources []*ast.SourceFile, textOf func(*ast.SourceFile) []byte, options *core.CompilerOptions) *compiler.Program {
	files := map[string]*ast.SourceFile{}
	texts := map[string][]byte{}
	var roots []string
	for _, source := range sources {
		fileName := source.FileName()
		if files[fileName] == nil {
			roots = append(roots, fileName)
		}
		files[fileName] = source
		texts[fileName] = textOf(source)
	}
	first := sources[0]
	directory := tspath.GetDirectoryPath(first.FileName())
	caseSensitive := tspath.ToPath(first.FileName(), directory, true) == first.Path()
	host := &programHost{
		files:     files,
		directory: directory,
		fs:        bundled.WrapFS(vfstest.FromMap(texts, caseSensitive)),
	}
	commandLine := tsoptions.NewParsedCommandLine(options, roots, tspath.ComparePathsOptions{
		UseCaseSensitiveFileNames: caseSensitive,
		CurrentDirectory:          directory,
	})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: commandLine, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	return program
}

// isolatedHelper: the helper reads nothing declared outside itself but a few globals, is only ever called directly
// and holds no comment, so a new module can hold it alone.
func isolatedHelper(site *duplicateSite, typeChecker *checker.Checker) bool {
	fn := site.fn
	name := fn.Name()
	var movable func(node *ast.Node) bool
	movable = func(node *ast.Node) bool {
		if ast.IsTaggedTemplateExpression(node) {
			return false
		}
		if ast.IsIdentifier(node) && isValueReference(node) {
			if node.Text() == name.Text() && node != name {
				return false
			}
			declaration := symbolDeclaration(typeChecker, node)
			if declaration == nil {
				return permittedHelperGlobals[node.Text()]
			}
			if sourceOf(declaration) != site.source || declaration.Pos() < fn.Pos() || declaration.End() > fn.End() {
				return false
			}
		}
		return !someChild(node, func(child *ast.Node) bool { return !movable(child) })
	}
	var directCallsOnly func(node *ast.Node) bool
	directCallsOnly = func(node *ast.Node) bool {
		if node == fn {
			return true
		}
		if ast.IsIdentifier(node) && node.Text() == name.Text() {
			owner := parent(node)
			return owner != nil && ast.IsCallExpression(owner) && owner.Expression() == node
		}
		return !someChild(node, func(child *ast.Node) bool { return !directCallsOnly(child) })
	}
	return movable(fn) && directCallsOnly(site.source.AsNode()) && !nameUsed(site.source.AsNode(), "eval") &&
		!commentMarker.MatchString(text(fn))
}

// capitalized is name[0].toUpperCase() + name.slice(1).
func capitalized(name string) string {
	character, size := utf8.DecodeRuneInString(name)
	if size == 0 || character > 0xFFFF || character == utf8.RuneError {
		return name
	}
	return jskit.ToUpperCase(name[:size]) + name[size:]
}
