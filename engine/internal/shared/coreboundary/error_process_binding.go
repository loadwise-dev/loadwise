// Port of lib/reliability/error-process-binding.ts.
package coreboundary

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// nodeTypePath is `/(?:^|\/)node_modules\/@types\/node\//`.
const nodeTypePath = "node_modules/@types/node/"

// writesByFile is the WeakMap of possibleWrites; the writes are a pure function of the file.
var writesByFile rule.Memo[*ast.SourceFile, []*ast.Node]

func hasNodeTypePath(fileName string) bool {
	return strings.HasPrefix(fileName, nodeTypePath) || strings.Contains(fileName, "/"+nodeTypePath)
}

func isBuiltinProcessImport(node *ast.Node, typeChecker *checker.Checker) bool {
	binding := coresyntaxast.ResolveImportedBinding(node, typeChecker, nil)
	if binding == nil || binding.Module != "process" || binding.Exported == nil {
		return false
	}
	if *binding.Exported == "*" {
		return true
	}
	allowRequire := false
	return *binding.Exported == "default" &&
		coresyntaxast.ResolveImportedBinding(node, typeChecker, &coresyntaxast.ImportBindingOptions{AllowRequire: &allowRequire}) != nil
}

func isAmbientNodeProcess(declaration *ast.Node, typeChecker *checker.Checker) bool {
	source := ast.GetSourceFileOfNode(declaration)
	if !source.IsDeclarationFile {
		return false
	}
	if hasNodeTypePath(system.NormalizeSlashes(source.FileName())) {
		return true
	}
	if !ast.IsVariableDeclaration(declaration) || tsx.DeclaredType(declaration) == nil || !ast.IsTypeReferenceNode(declaration.Type()) {
		return false
	}
	name := declaration.Type().AsTypeReferenceNode().TypeName
	if !ast.IsQualifiedName(name) ||
		!ast.IsIdentifier(name.AsQualifiedName().Left) ||
		name.AsQualifiedName().Left.Text() != "NodeJS" ||
		name.AsQualifiedName().Right.Text() != "Process" {
		return false
	}
	processType := typeChecker.GetTypeAtLocation(declaration.Type())
	for _, member := range []string{"exit", "exitCode", "env", "versions"} {
		if typeChecker.GetPropertyOfType(processType, member) == nil {
			return false
		}
	}
	return true
}

// TypeScript may represent a sibling JavaScript assignment to process.env.FOO as an
// assignment declaration of the receiver, even though it does not introduce a process binding.
// excludedFile may be nil.
func isSyntheticReceiver(declaration *ast.Node, name string, excludedFile *ast.SourceFile) bool {
	if !ast.IsIdentifier(declaration) || declaration.Text() != name {
		return false
	}
	file := ast.GetSourceFileOfNode(declaration)
	if file == excludedFile || file.Flags&ast.NodeFlagsJavaScriptFile == 0 {
		return false
	}
	member := declaration
	for ast.IsPropertyAccessExpression(tsx.Parent(member)) || ast.IsElementAccessExpression(tsx.Parent(member)) {
		if expressionOf(tsx.Parent(member)) != member {
			break
		}
		member = tsx.Parent(member)
	}
	if member == declaration || !ast.IsBinaryExpression(tsx.Parent(member)) {
		return false
	}
	assignment := tsx.Parent(member).AsBinaryExpression()
	return tsx.Unreparse(assignment.Left) == member && assignment.OperatorToken.Kind == ast.KindEqualsToken
}

func possibleWrites(file *ast.SourceFile) []*ast.Node {
	return writesByFile.Get(file, func() []*ast.Node {
		writes := []*ast.Node{}
		if !strings.Contains(file.Text(), "process") {
			return writes
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			key, hasKey := coresyntaxast.StaticMemberName(node)
			if (ast.IsIdentifier(node) && node.Text() == "process") ||
				((ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node)) &&
					hasKey && (key == "process" || key == "exit")) {
				target := sharedmisc.OutermostExpression(node)
				if ast.IsAssignmentTarget(target) || ast.IsDeleteExpression(tsx.Parent(target)) {
					writes = append(writes, node)
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(file.AsNode())
		return writes
	})
}

func isGlobalAlias(node *ast.Node, typeChecker *checker.Checker) bool {
	if coresyntaxast.IsUnshadowedGlobal(node, "globalThis", typeChecker) || coresyntaxast.IsUnshadowedGlobal(node, "global", typeChecker) {
		return true
	}
	if !ast.IsIdentifier(node) || node.Text() != "global" {
		return false
	}
	symbol := sharedmisc.SymbolOf(node, typeChecker)
	if symbol == nil || symbol.Flags&ast.SymbolFlagsAssignment == 0 || len(symbol.Declarations) == 0 {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if !isSyntheticReceiver(declaration, "global", nil) {
			return false
		}
	}
	return true
}

func globalProcessMember(node *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node) {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(node)
	return ok && name == "process" && isGlobalAlias(sharedmisc.UnwrapExpression(expressionOf(node)), typeChecker)
}

func processReceiver(node *ast.Node, symbol *ast.Symbol, typeChecker *checker.Checker) bool {
	if globalProcessMember(node, typeChecker) {
		return true
	}
	if !ast.IsIdentifier(node) {
		return false
	}
	return isBuiltinProcessImport(node, typeChecker) ||
		(node.Text() == "process" && (sharedmisc.SymbolOf(node, typeChecker) == symbol || coresyntaxast.IsUnshadowedGlobal(node, "process", typeChecker)))
}

func unreferencedPrivateFunction(write *ast.Node, typeChecker *checker.Checker) bool {
	scope := tsx.FindAncestor(write, ast.IsFunctionLike)
	if scope == nil || !ast.IsFunctionDeclaration(scope) || scope.Name() == nil {
		return false
	}
	if modifiers := scope.Modifiers(); modifiers != nil {
		for _, modifier := range modifiers.Nodes {
			if modifier.Kind == ast.KindExportKeyword || modifier.Kind == ast.KindDefaultKeyword {
				return false
			}
		}
	}
	// Ordinary script top-level declarations can be called from other input files.
	source := ast.GetSourceFileOfNode(scope)
	if tsx.Parent(scope) == source.AsNode() && !ast.IsExternalModule(source) && !strings.HasSuffix(source.FileName(), ".mjs") {
		return false
	}
	symbol := sharedmisc.SymbolOf(scope.Name(), typeChecker)
	if symbol == nil {
		return false
	}
	references, _ := sharedmisc.IdentifiersByName(source.AsNode()).Get(scope.Name().Text())
	for _, reference := range references {
		if reference != scope.Name() && sharedmisc.SymbolOf(reference, typeChecker) == symbol {
			return false
		}
	}
	return true
}

func afterDirectExit(write *ast.Node, reference *ast.Node) bool {
	receiver := sharedmisc.OutermostExpression(reference)
	member := tsx.Parent(receiver)
	if !ast.IsPropertyAccessExpression(member) && !ast.IsElementAccessExpression(member) {
		return false
	}
	call := tsx.Parent(member)
	if !ast.IsCallExpression(call) || expressionOf(call) != member || call.AsCallExpression().QuestionDotToken != nil || accessQuestionDot(member) != nil {
		return false
	}
	statement := tsx.Parent(sharedmisc.OutermostExpression(call))
	if !ast.IsExpressionStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
		return false
	}
	for node := write; tsx.Parent(node) != nil; node = tsx.Parent(node) {
		if ast.IsFunctionLike(node) || ast.IsClassLike(node) {
			return false
		}
		if tsx.Parent(node) == tsx.Parent(statement) {
			return node.Pos() >= statement.End()
		}
	}
	return false
}

func changesProcess(target *ast.Node, reference *ast.Node, member string, global bool, typeChecker *checker.Checker) bool {
	symbol := sharedmisc.SymbolOf(reference, typeChecker)
	if global && (globalProcessMember(target, typeChecker) ||
		(ast.IsIdentifier(target) && target.Text() == "process" && sharedmisc.SymbolOf(target, typeChecker) == symbol)) {
		assignment := tsx.Parent(sharedmisc.OutermostExpression(target))
		if !ast.IsBinaryExpression(assignment) {
			return true
		}
		binary := assignment.AsBinaryExpression()
		operator := binary.OperatorToken.Kind
		return !((operator == ast.KindQuestionQuestionEqualsToken || operator == ast.KindBarBarEqualsToken) &&
			isBuiltinProcessImport(sharedmisc.UnwrapExpression(binary.Right), typeChecker))
	}
	if member != "exit" || !(ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target)) {
		return false
	}
	name, ok := coresyntaxast.StaticMemberName(target)
	return ok && name == "exit" && processReceiver(sharedmisc.UnwrapExpression(expressionOf(target)), symbol, typeChecker)
}

// processSources returns nil where the TS returns undefined.
func processSources(node *ast.Node, typeChecker *checker.Checker, global bool) []*ast.SourceFile {
	symbol := sharedmisc.SymbolOf(node, typeChecker)
	caller := ast.GetSourceFileOfNode(node)
	sources := []*ast.SourceFile{caller}
	addSource := func(file *ast.SourceFile) {
		if !slices.Contains(sources, file) {
			sources = append(sources, file)
		}
	}
	var declarations []*ast.Node
	if global && symbol != nil {
		declarations = symbol.Declarations
	}
	for _, declaration := range declarations {
		file := ast.GetSourceFileOfNode(declaration)
		if isAmbientNodeProcess(declaration, typeChecker) {
			continue
		}
		if symbol.Flags&ast.SymbolFlagsAssignment == 0 || !isSyntheticReceiver(declaration, "process", caller) {
			return nil
		}
		addSource(file)
	}
	for _, statement := range tsx.Statements(caller.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		importDeclaration := statement.AsImportDeclaration()
		if importDeclaration.ImportClause != nil ||
			!ast.IsStringLiteralLike(importDeclaration.ModuleSpecifier) ||
			!strings.HasPrefix(importDeclaration.ModuleSpecifier.Text(), ".") {
			continue
		}
		moduleSymbol := typeChecker.GetSymbolAtLocation(importDeclaration.ModuleSpecifier)
		if moduleSymbol == nil {
			continue
		}
		for _, candidate := range moduleSymbol.Declarations {
			if !ast.IsSourceFile(candidate) {
				continue
			}
			if imported := candidate.AsSourceFile(); !imported.IsDeclarationFile {
				addSource(imported)
			}
			break
		}
	}
	return sources
}

// JavaScript writes to a global in another file need not appear in the native
// checker's declaration list. Index only candidate source files once per program.
var processReassignments = rule.NewKey[[]*ast.SourceFile]("H-rel-core-boundary.processReassignments")

func siblingProcessWrites(program *rule.Program) []*ast.SourceFile {
	return processReassignments.InProgram(program, func() []*ast.SourceFile {
		var sources []*ast.SourceFile
		for _, source := range program.TS.SourceFiles() {
			if source.Flags&ast.NodeFlagsJavaScriptFile == 0 {
				continue
			}
			for _, write := range possibleWrites(source) {
				if ast.IsIdentifier(write) && write.Text() == "process" {
					sources = append(sources, source)
					break
				}
			}
		}
		return sources
	})
}

// IsProcess accepts the Node global or a process module import and rejects local lookalikes.
func IsProcess(node *ast.Node, context *rule.Context, member string) bool {
	typeChecker := context.Checker
	if !ast.IsIdentifier(node) {
		return false
	}
	if typeChecker == nil {
		return node.Text() == "process"
	}
	global := !isBuiltinProcessImport(node, typeChecker)
	if global && node.Text() != "process" {
		return false
	}
	sources := processSources(node, typeChecker, global)
	if sources == nil {
		return false
	}
	if global && context.Program != nil {
		for _, source := range siblingProcessWrites(context.Program) {
			if !slices.Contains(sources, source) {
				sources = append(sources, source)
			}
		}
	}
	for _, source := range sources {
		for _, write := range possibleWrites(source) {
			if changesProcess(write, node, member, global, typeChecker) &&
				!(member == "exit" && afterDirectExit(write, node)) &&
				!unreferencedPrivateFunction(write, typeChecker) {
				return false
			}
		}
	}
	return true
}
