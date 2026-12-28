package syntaxops

import (
	"context"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// helperCallsAt of lib/shared/agent/model-suggestions.ts, up to the point where Node looks for the module on disk:
// the calls on a line, and those building the local variables it reads, whose callee is one of the file's imports.

const maxVariableHops = 3

type importedCallsInput struct {
	File  string `json:"file"`
	Text  string `json:"text"`
	Lines []int  `json:"lines"`
}

type importedName struct {
	module, exported string
}

type importedCall struct {
	Module string `json:"module"`
	// Exported is the imported name, `default`, or `*` for a namespace import.
	Exported string `json:"exported"`
	// Member is the property called, when the callee is `name.member(...)`.
	Member string `json:"member,omitempty"`
}

func importedNames(source *ast.SourceFile) map[string]importedName {
	names := map[string]importedName{}
	for _, statement := range source.Statements.Nodes {
		if statement.Kind != ast.KindImportDeclaration {
			continue
		}
		module, ok := stringSpecifier(statement)
		clause := statement.AsImportDeclaration().ImportClause
		if !ok || clause == nil || clause.IsTypeOnly() {
			continue
		}
		if name := clause.Name(); name != nil {
			names[name.Text()] = importedName{module, "default"}
		}
		bindings := clause.AsImportClause().NamedBindings
		switch {
		case bindings == nil:
		case bindings.Kind == ast.KindNamespaceImport:
			names[bindings.Name().Text()] = importedName{module, "*"}
		case bindings.Kind == ast.KindNamedImports:
			for _, element := range bindings.Elements() {
				if element.IsTypeOnly() {
					continue
				}
				exported := element.Name()
				if property := element.AsImportSpecifier().PropertyName; property != nil {
					exported = property
				}
				names[element.Name().Text()] = importedName{module, exported.Text()}
			}
		}
	}
	return names
}

type callSearch struct {
	source  *ast.SourceFile
	checker *checker.Checker
	imports map[string]importedName
}

func (search callSearch) line(position int) int { return tsx.ECMALine(search.source, position) + 1 }

func (search callSearch) startLine(node *ast.Node) int {
	return search.line(scanner.GetTokenPosOfNode(node, search.source, false))
}

// Statements that hold other statements are searched through rather than read as a whole.
func isContainer(statement *ast.Node) bool {
	switch statement.Kind {
	case ast.KindFunctionDeclaration, ast.KindClassDeclaration, ast.KindIfStatement, ast.KindForStatement,
		ast.KindForOfStatement, ast.KindForInStatement, ast.KindWhileStatement, ast.KindTryStatement, ast.KindModuleDeclaration:
		return true
	}
	return false
}

// reaching returns the calls that start on the line, and those of the variables that line reads, a few hops back. A
// variable is followed to the declaration its name binds to, so a same-named one elsewhere is not.
func (search callSearch) reaching(line int) []*ast.Node {
	var calls []*ast.Node
	visited := map[*ast.Node]bool{}
	var walk func(node *ast.Node, atLine, hops int)
	walk = func(node *ast.Node, atLine, hops int) {
		if atLine > 0 && search.startLine(node) > atLine {
			return
		}
		if ast.IsCallExpression(node) && (atLine == 0 || search.startLine(node) == atLine) {
			calls = append(calls, node)
		}
		if ast.IsIdentifier(node) && hops < maxVariableHops {
			if symbol := search.checker.GetSymbolAtLocation(node); symbol != nil {
				declaration := symbol.ValueDeclaration
				if declaration != nil && ast.IsVariableDeclaration(declaration) && ast.GetSourceFileOfNode(declaration) == search.source &&
					declaration.Initializer() != nil && !visited[declaration] {
					visited[declaration] = true
					walk(declaration.Initializer(), 0, hops+1)
				}
			}
		}
		for _, child := range childrenOf(node) {
			walk(child, atLine, hops)
		}
	}
	var findLine func(node *ast.Node)
	findLine = func(node *ast.Node) {
		if ast.IsStatement(node) && node.Kind != ast.KindBlock && search.startLine(node) <= line &&
			search.line(node.End()) >= line && !isContainer(node) {
			walk(node, line, 0)
			return
		}
		for _, child := range childrenOf(node) {
			findLine(child)
		}
	}
	findLine(search.source.AsNode())
	return calls
}

// imported is the import a call's callee goes through, unless a local shadows the name.
func (search callSearch) imported(call *ast.Node) (importedCall, bool) {
	callee := call.Expression()
	name, member := callee, ""
	if ast.IsPropertyAccessExpression(callee) && ast.IsIdentifier(callee.Expression()) {
		name, member = callee.Expression(), callee.Name().Text()
	}
	if !ast.IsIdentifier(name) {
		return importedCall{}, false
	}
	symbol := search.checker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return importedCall{}, false
	}
	switch symbol.Declarations[0].Kind {
	case ast.KindImportSpecifier, ast.KindImportClause, ast.KindNamespaceImport:
	default:
		return importedCall{}, false
	}
	imported, ok := search.imports[name.Text()]
	if !ok {
		return importedCall{}, false
	}
	return importedCall{imported.module, imported.exported, member}, true
}

func importedCalls(input importedCallsInput) (any, error) {
	fileName := tspath.GetNormalizedAbsolutePath(tspath.NormalizeSlashes(input.File), "/")
	fileSystem := newOverlayFS(newDiskFS(), map[string]*string{fileName: &input.Text})
	options := &core.CompilerOptions{NoLib: core.TSTrue, NoResolve: core.TSTrue, AllowJs: core.TSTrue, Types: []string{}}
	config := tsoptions.NewParsedCommandLine(options, []string{fileName}, tspath.ComparePathsOptions{
		UseCaseSensitiveFileNames: fileSystem.UseCaseSensitiveFileNames(), CurrentDirectory: tspath.GetDirectoryPath(fileName),
	})
	program := newProgram(config, newHost(fileSystem, tspath.GetDirectoryPath(fileName), &sourceCache{}))
	source := program.GetSourceFile(fileName)
	result := make([][]importedCall, len(input.Lines))
	var search callSearch
	if source != nil {
		typeChecker, release := program.GetTypeChecker(context.Background())
		defer release()
		search = callSearch{source, typeChecker, importedNames(source)}
	}
	for index, line := range input.Lines {
		result[index] = []importedCall{}
		if source == nil {
			continue
		}
		for _, call := range search.reaching(line) {
			if imported, ok := search.imported(call); ok {
				result[index] = append(result[index], imported)
			}
		}
	}
	return map[string]any{"calls": result}, nil
}
