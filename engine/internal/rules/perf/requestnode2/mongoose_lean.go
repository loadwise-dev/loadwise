// Port of lib/performance/request/mongoose-lean.ts.
package requestnode2

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"

	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestwebhook"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const (
	mongooseModule  = "mongoose"
	leanOption      = "lean"
	maxOptionsDepth = 8
)

func mongooseFindMethod(method string) bool {
	return method == "find" || method == "findOne" || method == "findById"
}

func mongooseQueryModifier(method string) bool {
	switch method {
	case "select", "sort", "limit", "skip", "where", "populate", "session", "exec", leanOption,
		"collation", "hint", "maxTimeMS", "read", "batchSize", "setOptions":
		return true
	}
	return false
}

// A mongoose import or a top-level const mongoose = require('mongoose').
func hasMongooseImport(sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if ast.IsImportDeclaration(statement) {
			specifier := statement.ModuleSpecifier()
			if ast.IsStringLiteral(specifier) && specifier.Text() == mongooseModule {
				return true
			}
		}
		if ast.IsVariableStatement(statement) {
			for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				if module, ok := requestnode.RequiredModuleOf(declaration, typeChecker); ok && module == mongooseModule {
					return true
				}
			}
		}
	}
	return false
}

func isModelRead(call, callee *ast.Node, sourceFile *ast.SourceFile, context *rule.Context, declarations []*ast.Node) bool {
	if !mongooseFindMethod(callee.Name().Text()) {
		return false
	}
	if perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{mongooseModule}) {
		return true
	}
	if declarations == nil {
		declarations = perfanalysis.SymbolDeclarations(callee, context.Checker)
	}
	if len(declarations) != 0 || !hasMongooseImport(sourceFile, context.Checker) {
		return false
	}
	firstArg := readArgument(call, 0)
	return firstArg == nil || (!ast.IsArrowFunction(firstArg) && !ast.IsFunctionExpression(firstArg))
}

func readArgument(call *ast.Node, index int) *ast.Node {
	arguments := tsx.Arguments(call)
	if index >= len(arguments) {
		return nil
	}
	return tsx.Unreparse(arguments[index])
}

func leanEnabled(expression *ast.Node, typeChecker *checker.Checker, depth int) bool {
	value := sharedmisc.UnwrapExpression(expression)
	if depth < maxOptionsDepth && ast.IsIdentifier(value) {
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		return initializer != nil && leanEnabled(initializer, typeChecker, depth+1)
	}
	return value.Kind == ast.KindTrueKeyword || ast.IsObjectLiteralExpression(value)
}

// Undefined means no override. Unknown writes, spreads or values cannot establish lean mode.
func readLeanOption(expression *ast.Node, typeChecker *checker.Checker, depth int) (enabled, overrides bool) {
	if expression == nil {
		return false, false
	}
	if depth >= maxOptionsDepth {
		return false, true
	}
	options := sharedmisc.UnwrapExpression(expression)
	if ast.IsIdentifier(options) {
		literal := sharedmisc.ConstInitializer(options, typeChecker)
		if literal == nil || !ast.IsObjectLiteralExpression(literal) ||
			requestnode.MayWriteLimit(literal, options, []string{leanOption}, []string{leanOption}, typeChecker) {
			return false, true
		}
		options = literal
	}
	if !ast.IsObjectLiteralExpression(options) {
		return false, true
	}
	properties := options.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsSpreadAssignment(property) {
			if spreadLean, ok := readLeanOption(tsx.Unreparse(property.Expression()), typeChecker, depth+1); ok {
				return spreadLean, true
			}
			continue
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !known && property.Name() != nil && ast.IsComputedPropertyName(property.Name()) {
			return false, true
		}
		if name == leanOption {
			return ast.IsPropertyAssignment(property) && leanEnabled(tsx.Unreparse(property.Initializer()), typeChecker, 0), true
		}
	}
	return false, false
}

func unwrapQueryChain(call *ast.Node, typeChecker *checker.Checker, modelRead bool) (outer *ast.Node, hasLean bool) {
	current := call
	// The second model argument is projection, even for an object with a field named "lean".
	if modelRead {
		hasLean, _ = readLeanOption(readArgument(call, 2), typeChecker, 0)
	}
	for parent := tsx.Parent(current); parent != nil; parent = tsx.Parent(current) {
		if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != current {
			break
		}
		nextCall := tsx.Parent(parent)
		if nextCall == nil || !ast.IsCallExpression(nextCall) || tsx.Unreparse(nextCall.Expression()) != parent {
			break
		}
		method := parent.Name().Text()
		if method == leanOption {
			argument := readArgument(nextCall, 0)
			hasLean = argument == nil || leanEnabled(argument, typeChecker, 0)
		}
		if method == "setOptions" {
			if override, ok := readLeanOption(readArgument(nextCall, 0), typeChecker, 0); ok {
				hasLean = override
			}
		}
		if !mongooseQueryModifier(method) {
			break
		}
		current = nextCall
	}
	outer = current
	for parent := tsx.Parent(outer); parent != nil && (ast.IsAwaitExpression(parent) || ast.IsParenthesizedExpression(parent)); parent = tsx.Parent(outer) {
		outer = parent
	}
	return outer, hasLean
}

// A repository method is distinct from a model. Report a wrapper only when its implementation
// shows a hydrated model document that it immediately uses as a plain object.
func convertsReadDocument(outer *ast.Node, typeChecker *checker.Checker) bool {
	declaration := requestwebhook.InitializedVariable(outer)
	if declaration == nil {
		return false
	}
	converted := func(value *ast.Node) bool {
		document := requestwebhook.InitializedVariable(value)
		if document == nil {
			return false
		}
		uses := requestnode.BindingUses(document, typeChecker)
		isToObjectCall := func(use *ast.Node) bool {
			reference := sharedmisc.OutermostExpression(use)
			member := tsx.Parent(reference)
			if !(ast.IsPropertyAccessExpression(member) || ast.IsElementAccessExpression(member)) || tsx.Unreparse(member.Expression()) != reference {
				return false
			}
			name, _ := coresyntaxast.StaticMemberName(member)
			parent := tsx.Parent(member)
			return name == "toObject" && ast.IsCallExpression(parent) && tsx.Unreparse(parent.Expression()) == member
		}
		// A null check before toObject() (if (!doc) return null;) leaves the document unused otherwise.
		isNullCheck := func(use *ast.Node) bool {
			reference := sharedmisc.OutermostExpression(use)
			return requestwebhook.IsSafeTruthinessCheck(reference, tsx.Parent(reference))
		}
		if !slices.ContainsFunc(uses, isToObjectCall) {
			return false
		}
		for _, use := range uses {
			if !isToObjectCall(use) && !isNullCheck(use) {
				return false
			}
		}
		return true
	}
	if ast.IsAwaitExpression(sharedmisc.UnwrapExpression(outer)) {
		return converted(outer)
	}
	for _, use := range requestnode.BindingUses(declaration, typeChecker) {
		awaited := tsx.Parent(use)
		if ast.IsAwaitExpression(awaited) && tsx.Unreparse(awaited.Expression()) == use && converted(awaited) {
			return true
		}
	}
	return false
}

func hasHydratingRepositoryRead(declarations []*ast.Node, context *rule.Context) bool {
	var implementation *ast.Node
	for _, declaration := range declarations {
		if ast.IsMethodDeclaration(declaration) && declaration.Body() != nil {
			implementation = declaration
			break
		}
	}
	if implementation == nil {
		return false
	}
	sourceFile := ast.GetSourceFileOfNode(implementation)
	var findRead func(*ast.Node) bool
	findRead = func(node *ast.Node) bool {
		if ast.IsFunctionLike(node) {
			return false
		}
		if ast.IsCallExpression(node) {
			callee := sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))
			if ast.IsPropertyAccessExpression(callee) && isModelRead(node, callee, sourceFile, context, nil) {
				outer, hasLean := unwrapQueryChain(node, context.Checker, true)
				if !hasLean && convertsReadDocument(outer, context.Checker) {
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, findRead)
	}
	return tsx.ForEachChildUntil(implementation.Body(), findRead)
}

func hasSchemaVirtuals(sourceFile *ast.SourceFile) bool {
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "virtual" {
				return true
			}
		}
		if ast.IsPropertyAssignment(node) {
			name, _ := coresyntaxast.StaticPropertyName(node.Name(), nil)
			if name == "virtuals" && sharedmisc.UnwrapExpression(tsx.Unreparse(node.Initializer())).Kind == ast.KindTrueKeyword {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return visit(sourceFile.AsNode())
}

func modelUsesVirtuals(callee *ast.Node, sourceFile *ast.SourceFile, typeChecker *checker.Checker) bool {
	if hasSchemaVirtuals(sourceFile) {
		return true
	}
	checkedFiles := map[*ast.SourceFile]bool{sourceFile: true}
	queue := slices.Clone(perfanalysis.SymbolDeclarations(tsx.Unreparse(callee.Expression()), typeChecker))
	for len(queue) > 0 {
		declaration := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if declaration == nil {
			continue
		}
		file := ast.GetSourceFileOfNode(declaration)
		if file.IsDeclarationFile {
			continue
		}
		if !checkedFiles[file] {
			checkedFiles[file] = true
			if hasSchemaVirtuals(file) {
				return true
			}
		}
		if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
			requestwebhook.QueueReferencedDeclarations(tsx.Unreparse(declaration.Initializer()), typeChecker, checkedFiles, &queue)
		}
	}
	return false
}

func checkMongooseMissingLean(call *ast.Node, sourceFile *ast.SourceFile, context *rule.Context) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || !mongooseFindMethod(callee.Name().Text()) {
		return
	}
	typeChecker := context.Checker
	declarations := perfanalysis.SymbolDeclarations(callee, typeChecker)
	modelRead := isModelRead(call, callee, sourceFile, context, declarations)
	if !modelRead && (!hasMongooseImport(sourceFile, typeChecker) || !hasHydratingRepositoryRead(declarations, context)) {
		return
	}
	if modelUsesVirtuals(callee, sourceFile, typeChecker) {
		return
	}
	outer, hasLean := unwrapQueryChain(call, typeChecker, modelRead)
	if hasLean {
		return
	}
	isArrayRead := callee.Name().Text() == "find"
	declaration := requestwebhook.InitializedVariable(outer)
	if requestwebhook.IsDirectReadReturnOrSerialize(outer) || (declaration != nil && requestwebhook.IsVariableReturnedOrSerialized(declaration, typeChecker, isArrayRead)) {
		context.Report(call, "mongoose-missing-lean", "Mongoose read query is returned or serialized without .lean(), paying full Document hydration overhead.", "", nil)
	}
}
