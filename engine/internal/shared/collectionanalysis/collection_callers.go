// The functions a collection trace steps into and the call sites that feed a parameter, across the
// files of the program. Kept apart from the classifier so the provenance walk stays small.
package collectionanalysis

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type resolveSymbol = func(node *ast.Node) *ast.Symbol

const maxParameterCallers = 10

// callersByProgram is keyed by program too: callers depend on the program's files, and an editor reuses function nodes
// across programs. A cached TS undefined is a cachedCallers with ok false.
var callersByProgram = rule.NewKey[map[*ast.Node]cachedCallers]("H-collection-analysis.callersByProgram")

type cachedCallers struct {
	callers []*ast.Node
	ok      bool
}

// Per file, its identifiers by name, and per identifier the declaration it resolves to: every traced
// function then only resolves the identifiers it has not seen yet, instead of re-walking each file.
// Source files never change, so identifiersByFile is a pure memo.
var identifiersByFile rule.Memo[*ast.SourceFile, map[string][]*ast.Node]

// resolvedByProgram is keyed by program too: an editor can reuse an unchanged file in a new program whose imports
// resolve elsewhere. A nil declaration is a cached TS undefined.
var resolvedByProgram = rule.NewKey[map[*ast.Node]*ast.Node]("H-collection-analysis.resolvedByProgram")

var exportsMention = jsre.MustCompile(`\b(?:module\.)?exports\b`, "")

func IsFunctionWithBody(node *ast.Node) bool {
	return (ast.IsFunctionDeclaration(node) ||
		ast.IsMethodDeclaration(node) ||
		ast.IsFunctionExpression(node) ||
		ast.IsArrowFunction(node) ||
		ast.IsGetAccessorDeclaration(node)) &&
		node.Body() != nil
}

func ReturnedExpressions(fn *ast.Node) []*ast.Node {
	body := fn.Body()
	if body == nil {
		return []*ast.Node{}
	}
	if !ast.IsBlock(body) {
		return []*ast.Node{body}
	}
	returned := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node != body && ast.IsFunctionLike(node) {
			return
		}
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			returned = append(returned, node.Expression())
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return returned
}

func isProjectSource(file *ast.SourceFile) bool {
	return !file.IsDeclarationFile && !strings.Contains(file.FileName(), "/node_modules/")
}

// The project function a callee names, in this file or an imported one; package code is opaque. Nil when none.
func CalledFunction(call *ast.Node, resolve resolveSymbol) *ast.Node {
	callee := call.Expression()
	name := callee
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	}
	symbol := resolve(name)
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if !isProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return nil
	}
	if IsFunctionWithBody(declaration) {
		return declaration
	}
	if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
		initializer := skipOuter(declaration.Initializer())
		if IsFunctionWithBody(initializer) {
			return initializer
		}
	}
	return nil
}

func functionName(fn *ast.Node) *ast.Node {
	// A default export can be imported under any name, so a name search would miss its callers.
	if ast.GetCombinedModifierFlags(fn)&ast.ModifierFlagsDefault != 0 {
		return nil
	}
	if name := fn.Name(); name != nil && ast.IsIdentifier(name) {
		return name
	}
	parent := tsx.Parent(fn)
	if (ast.IsVariableDeclaration(parent) || ast.IsPropertyAssignment(parent)) && ast.IsIdentifier(parent.Name()) {
		return parent.Name()
	}
	return nil
}

// calleeOf is the property access `reference` names the member of, or the reference itself.
func calleeOf(reference *ast.Node) *ast.Node {
	parent := tsx.Parent(reference)
	if ast.IsPropertyAccessExpression(parent) && parent.Name() == reference {
		return parent
	}
	return reference
}

// The call `reference` makes; nil when the function is used as a value instead.
func invocationOf(reference *ast.Node) *ast.Node {
	callee := calleeOf(reference)
	parent := tsx.Parent(callee)
	if ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == callee {
		return parent
	}
	return nil
}

// Uses that neither call the function nor hand it on: types, and imports or re-exports
// that keep its name, so the calls they lead to are still found by name.
func isPassiveUse(reference *ast.Node) bool {
	callee := calleeOf(reference)
	parent := tsx.Parent(callee)
	if ast.IsImportSpecifier(parent) {
		return parent.AsImportSpecifier().PropertyName == nil
	}
	if ast.IsExportSpecifier(parent) {
		return parent.AsExportSpecifier().PropertyName == nil
	}
	return ast.IsTypeQueryNode(parent)
}

func identifiersNamed(file *ast.SourceFile, name string) []*ast.Node {
	byName := identifiersByFile.Get(file, func() map[string][]*ast.Node {
		index := map[string][]*ast.Node{}
		tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
			if ast.IsIdentifier(node) {
				index[node.Text()] = append(index[node.Text()], node)
			}
		})
		return index
	})
	return byName[name]
}

func resolvedDeclaration(identifier *ast.Node, program *compiler.Program, resolve resolveSymbol) *ast.Node {
	resolved := resolvedByProgram.InProgram(rule.ProgramOf(program), func() map[*ast.Node]*ast.Node {
		return map[*ast.Node]*ast.Node{}
	})
	declaration, known := resolved[identifier]
	if !known {
		if symbol := resolve(identifier); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
		resolved[identifier] = declaration
	}
	return declaration
}

// A function no other module can name: declared inside another scope, or at the top of an ES module
// without any export. Its callers can only be in its own file.
func isModulePrivate(fn *ast.Node, name *ast.Node) bool {
	declaration := fn
	if !ast.IsFunctionDeclaration(fn) {
		declaration = tsx.Parent(fn)
	}
	if !ast.IsFunctionDeclaration(declaration) && !ast.IsVariableDeclaration(declaration) {
		return false
	}
	statement := declaration
	if !ast.IsFunctionDeclaration(declaration) {
		statement = tsx.Parent(tsx.Parent(declaration))
	}
	source := ast.GetSourceFileOfNode(fn)
	if tsx.Parent(statement) != source.AsNode() {
		return true
	}
	if !ast.IsExternalModule(source) || exportsMention.Test(source.Text()) {
		return false
	}
	modifierFlags := ast.GetCombinedModifierFlags(declaration)
	if modifierFlags&ast.ModifierFlagsExport != 0 || modifierFlags&ast.ModifierFlagsDefault != 0 {
		return false
	}
	for _, candidate := range tsx.Statements(source.AsNode()) {
		if ast.IsExportAssignment(candidate) &&
			ast.IsIdentifier(tsx.Unreparse(candidate.Expression())) &&
			tsx.Unreparse(candidate.Expression()).Text() == name.Text() {
			return false
		}
		if ast.IsExportDeclaration(candidate) && exportListNames(candidate, name) {
			return false
		}
	}
	return true
}

// exportListNames reports whether an `export { ... }` declaration exports the local binding called like name.
func exportListNames(declaration *ast.Node, name *ast.Node) bool {
	exportClause := declaration.AsExportDeclaration().ExportClause
	if exportClause == nil || !ast.IsNamedExports(exportClause) {
		return false
	}
	for _, element := range exportClause.AsNamedExports().Elements.Nodes {
		exported := element.AsExportSpecifier().PropertyName
		if exported == nil {
			exported = element.Name()
		}
		if exported.Text() == name.Text() {
			return true
		}
	}
	return false
}

func filesThatCanCall(fn *ast.Node, name *ast.Node, program *compiler.Program) []*ast.SourceFile {
	if isModulePrivate(fn, name) {
		return []*ast.SourceFile{ast.GetSourceFileOfNode(fn)}
	}
	files := []*ast.SourceFile{}
	for _, file := range program.GetSourceFiles() {
		if isProjectSource(file) {
			files = append(files, file)
		}
	}
	return files
}

// Adds the calls to `name` in `file` to `callers`; false when a use hands the function on as a value
// or the callers pass the limit.
type callerSearch struct {
	name    *ast.Node
	targets map[*ast.Node]bool
	callers []*ast.Node
}

func collectCallersInFile(file *ast.SourceFile, search *callerSearch, program *compiler.Program, resolve resolveSymbol) bool {
	for _, node := range identifiersNamed(file, search.name.Text()) {
		if node == search.name {
			continue
		}
		declaration := resolvedDeclaration(node, program, resolve)
		if declaration == nil || !search.targets[declaration] {
			continue
		}
		if site := invocationOf(node); site != nil {
			search.callers = append(search.callers, site)
		} else if !isPassiveUse(node) {
			return false
		}
		if len(search.callers) > maxParameterCallers {
			return false
		}
	}
	return true
}

// Every invocation of `fn` in the program; ok is false (TS undefined) when it is passed as a value or has too many callers.
func CallersOf(fn *ast.Node, program *compiler.Program, resolve resolveSymbol) (callers []*ast.Node, ok bool) {
	callersByFunction := callersByProgram.InProgram(rule.ProgramOf(program), func() map[*ast.Node]cachedCallers {
		return map[*ast.Node]cachedCallers{}
	})
	if cached, known := callersByFunction[fn]; known {
		return cached.callers, cached.ok
	}
	name := functionName(fn)
	if name != nil {
		callers, ok = collectCallers(fn, name, program, resolve)
	}
	callersByFunction[fn] = cachedCallers{callers: callers, ok: ok}
	return callers, ok
}

func collectCallers(fn *ast.Node, name *ast.Node, program *compiler.Program, resolve resolveSymbol) ([]*ast.Node, bool) {
	search := &callerSearch{
		name:    name,
		targets: map[*ast.Node]bool{fn: true, tsx.Parent(name): true},
		callers: []*ast.Node{},
	}
	// Tests call production code with small fixtures, which say nothing about the sizes it really gets.
	fileSystem := rule.ProgramOf(program).FS
	testCallersCount := requestnode.IsTestSource(fileSystem, ast.GetSourceFileOfNode(fn).FileName())
	for _, file := range filesThatCanCall(fn, name, program) {
		if !strings.Contains(file.Text(), name.Text()) {
			continue
		}
		if !testCallersCount && requestnode.IsTestSource(fileSystem, file.FileName()) {
			continue
		}
		if !collectCallersInFile(file, search, program, resolve) {
			return nil, false
		}
	}
	return search.callers, true
}
