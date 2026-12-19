// Port of lib/performance/query-loops/service-loop-mongo-entry.ts.
package servicecallsservice

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormormloop"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const (
	maximumForwardingDepth     = 4
	maximumForwardedParameters = 24
	maximumVisitedNodes        = 4000
)

// entryOrigins is `entryOrigins`: per program, the database parameters each package entry connects. One goroutine
// analyses a program, so the inner map needs no lock; the state is dropped with the program, like the WeakMap.
var entryOrigins = rule.NewKey[map[string]*jskit.Set[*ast.Node]]("H-service-calls-service.entryOrigins")

var legacyScriptFile = jsre.MustCompile(`\.[cm]?js$`, "i")

// LegacyMongoLoop is the object legacyMongoServiceLoop returns: { owner, declaration, operation }.
type LegacyMongoLoop struct {
	Owner       model.RepeatOwner
	Declaration *ast.Node
	Operation   *ast.Node
}

func hasLegacyMongoDriver(version string, isString bool) bool {
	if !isString {
		return false
	}
	// MongoDB's Node driver 3.0 changed MongoClient.connect from a Db result to a client.
	validated, ok := semverValidRange(version)
	return ok && semverSubset(validated, "2.x") && semverIntersects(validated, "2.x")
}

// stableParameter returns nil where the TS returns undefined.
func stableParameter(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(node) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsParameterDeclaration(declaration) || declaration.AsParameterDeclaration().DotDotDotToken != nil {
		return nil
	}
	writes := collections.WrittenBindings(tsx.Parent(declaration), typeChecker)
	if writes.Reassigned.Has(symbol) || writes.Mutated.Has(symbol) {
		return nil
	}
	if writes.Passed.Has(symbol) {
		references, _ := sharedmisc.IdentifiersByName(tsx.Parent(declaration)).Get(node.Text())
		for _, reference := range references {
			value := sharedmisc.OutermostExpression(reference)
			call := tsx.Parent(value)
			if !ast.IsCallExpression(call) {
				continue
			}
			arguments := tsx.Arguments(call)
			if len(arguments) > 0 &&
				tsx.Unreparse(arguments[0]) == value &&
				sharedmisc.SymbolOf(reference, typeChecker) == symbol &&
				collections.IsObjectAssign(call, typeChecker) {
				return nil
			}
		}
	}
	return declaration
}

func isGenerator(function model.FunctionWithBody) bool {
	bodyData := function.BodyData()
	return bodyData != nil && bodyData.AsteriskToken != nil
}

func stableMongoClient(connect *ast.Node, typeChecker *checker.Checker) bool {
	member := tsx.Unreparse(connect.Expression())
	if !ast.IsPropertyAccessExpression(member) || ast.IsOptionalChain(connect) {
		return false
	}
	receiver := ast.SkipOuterExpressions(member.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := sharedmisc.SymbolOf(receiver, typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	source := ast.GetSourceFileOfNode(receiver)
	references, _ := sharedmisc.IdentifiersByName(source.AsNode()).Get(receiver.Text())
	for _, reference := range references {
		if tsx.Parent(reference) == declaration || sharedmisc.SymbolOf(reference, typeChecker) != symbol {
			continue
		}
		value := sharedmisc.OutermostExpression(reference)
		access := tsx.Parent(value)
		if !(ast.IsPropertyAccessExpression(access) &&
			tsx.Unreparse(access.Expression()) == value &&
			access.Name().Text() == "connect" &&
			ast.IsCallExpression(tsx.Parent(access)) &&
			tsx.Unreparse(tsx.Parent(access).Expression()) == access) {
			return false
		}
	}
	return true
}

// readEntrySource returns nil where the TS returns undefined.
func readEntrySource(fileSystem vfs.FS, entry string, program *compiler.Program) *ast.SourceFile {
	// An unreadable, changing or oversized entry cannot provide connection evidence.
	text, err := system.ReadBoundedSource(fileSystem, entry, "MongoDB package entry")
	if err != nil {
		return nil
	}
	source := program.GetSourceFile(entry)
	if source == nil {
		return nil
	}
	if source.Text() == text || (strings.HasPrefix(text, "\uFEFF") && source.Text() == strings.TrimPrefix(text, "\uFEFF")) {
		return source
	}
	return nil
}

func entryDatabaseParameters(fileSystem vfs.FS, entry string, program *compiler.Program) *jskit.Set[*ast.Node] {
	engineProgram := rule.ProgramOf(program)
	byEntry := entryOrigins.InProgram(engineProgram, func() map[string]*jskit.Set[*ast.Node] { return map[string]*jskit.Set[*ast.Node]{} })
	if cached, found := byEntry[entry]; found {
		return cached
	}
	parameters := jskit.NewSet[*ast.Node]()
	byEntry[entry] = parameters
	source := readEntrySource(fileSystem, entry, program)
	if source == nil {
		return parameters
	}
	typeChecker := engineProgram.Checker
	remaining := maximumVisitedNodes

	// spend is `remaining-- <= 0`: it reports whether the budget was already used up, and always counts the visit.
	spend := func() bool {
		exhausted := remaining <= 0
		remaining--
		return exhausted
	}

	var follow func(scope model.FunctionWithBody, slot int, depth int)
	follow = func(scope model.FunctionWithBody, slot int, depth int) {
		if isGenerator(scope) {
			return
		}
		scopeParameters := tsx.Parameters(scope)
		if slot >= len(scopeParameters) {
			return
		}
		parameter := scopeParameters[slot]
		if stableParameter(parameter.Name(), typeChecker) != parameter || parameters.Has(parameter) {
			return
		}
		if parameters.Len() >= maximumForwardedParameters {
			return
		}
		parameters.Add(parameter)
		if depth == maximumForwardingDepth {
			return
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if spend() || ast.IsFunctionLike(node) || ast.IsClassLike(node) {
				return
			}
			if ast.IsCallExpression(node) || ast.IsNewExpression(node) {
				arguments := tsx.Arguments(node)
				index := -1
				for position, argument := range arguments {
					argument = tsx.Unreparse(argument)
					if ast.IsIdentifier(argument) && stableParameter(argument, typeChecker) == parameter {
						index = position
						break
					}
				}
				if index >= 0 && !containsSpread(arguments[:index]) {
					var target *ast.Node
					if signature := typeChecker.GetResolvedSignature(node); signature != nil {
						target = signature.Declaration()
					}
					if target != nil && ormormloop.IsProjectFunction(target) {
						follow(target, index, depth+1)
					}
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(scope.Body())
	}

	started := jskit.NewSet[*ast.Node]()
	var start func(expression *ast.Node, depth int)
	var startStatements func(statements []*ast.Node, depth int)
	start = func(expression *ast.Node, depth int) {
		if expression == nil || spend() {
			return
		}
		value := ast.SkipOuterExpressions(expression, ast.OEKAll)
		if ast.IsAwaitExpression(value) {
			start(value.Expression(), depth)
			return
		}
		if isMongoConnect(value, typeChecker) {
			arguments := tsx.Arguments(value)
			var callback *ast.Node
			if len(arguments) > 0 {
				callback = tsx.Unreparse(arguments[len(arguments)-1])
			}
			if stableMongoClient(value, typeChecker) && callback != nil && ormormloop.IsProjectFunction(callback) {
				follow(callback, 1, 0)
			}
			return
		}
		if depth >= maximumForwardingDepth ||
			!ast.IsCallExpression(value) ||
			ast.IsOptionalChain(value) ||
			!ast.IsIdentifier(tsx.Unreparse(value.Expression())) {
			return
		}
		callee := tsx.Unreparse(value.Expression())
		symbol := sharedmisc.SymbolOf(callee, typeChecker)
		var target *ast.Node
		if signature := typeChecker.GetResolvedSignature(value); signature != nil {
			target = signature.Declaration()
		}
		if target == nil || !ormormloop.IsProjectFunction(target) || isGenerator(target) ||
			ast.GetSourceFileOfNode(target) != source || started.Has(target) {
			return
		}
		if symbol == nil || symbol.ValueDeclaration != target {
			constant := collections.UnchangedConstant(callee, typeChecker)
			if constant == nil || constant.Binding.Initializer() != target {
				return
			}
		}
		if collections.WrittenBindings(source.AsNode(), typeChecker).Reassigned.Has(symbol) {
			return
		}
		started.Add(target)
		if ast.IsBlock(target.Body()) {
			startStatements(tsx.Statements(target.Body()), depth+1)
		} else {
			start(target.Body(), depth+1)
		}
	}

	startStatements = func(statements []*ast.Node, depth int) {
		for _, statement := range statements {
			if remaining <= 0 {
				break
			}
			if ast.IsExpressionStatement(statement) || ast.IsReturnStatement(statement) {
				start(statement.Expression(), depth)
			} else if ast.IsVariableStatement(statement) {
				for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
					start(declaration.Initializer(), depth)
				}
			}
			if ast.IsReturnStatement(statement) || ast.IsThrowStatement(statement) {
				break
			}
		}
	}
	startStatements(tsx.Statements(source.AsNode()), 0)
	return parameters
}

func containsSpread(nodes []*ast.Node) bool {
	for _, node := range nodes {
		if ast.IsSpreadElement(tsx.Unreparse(node)) {
			return true
		}
	}
	return false
}

// mongoRowsParameter returns nil where the TS returns undefined.
func mongoRowsParameter(owner *ast.Node, typeChecker *checker.Checker) *ast.Node {
	loop := tsx.Parent(owner)
	if !ast.IsCallExpression(loop) {
		return nil
	}
	loopArguments := tsx.Arguments(loop)
	if len(loopArguments) == 0 || tsx.Unreparse(loopArguments[0]) != owner || !ast.IsPropertyAccessExpression(tsx.Unreparse(loop.Expression())) {
		return nil
	}
	loopCallee := tsx.Unreparse(loop.Expression())
	if loopCallee.Name().Text() != "forEach" {
		return nil
	}
	rows := stableParameter(tsx.Unreparse(loopCallee.Expression()), typeChecker)
	if rows == nil {
		return nil
	}
	rowsOwner := tsx.Parent(rows)
	if rowsParameters := tsx.Parameters(rowsOwner); len(rowsParameters) < 2 || rowsParameters[1] != rows {
		return nil
	}
	materialize := tsx.Parent(rowsOwner)
	if !ast.IsCallExpression(materialize) {
		return nil
	}
	materializeArguments := tsx.Arguments(materialize)
	if len(materializeArguments) == 0 || tsx.Unreparse(materializeArguments[0]) != rowsOwner {
		return nil
	}
	materializeCallee := tsx.Unreparse(materialize.Expression())
	if !ast.IsPropertyAccessExpression(materializeCallee) || materializeCallee.Name().Text() != "toArray" {
		return nil
	}
	cursor := tsx.Unreparse(materializeCallee.Expression())
	if !ast.IsCallExpression(cursor) ||
		!ast.IsPropertyAccessExpression(tsx.Unreparse(cursor.Expression())) ||
		tsx.Unreparse(cursor.Expression()).Name().Text() != "find" {
		return nil
	}
	db := sourceMongoCollectionDb(tsx.Unreparse(tsx.Unreparse(cursor.Expression()).Expression()), typeChecker)
	if db == nil {
		return nil
	}
	parameter := stableParameter(db, typeChecker)
	if parameter != nil && len(tsx.Parameters(tsx.Parent(parameter))) == 1 {
		return parameter
	}
	return nil
}

func changesReceiverInArrow(node *ast.Node) bool {
	if (ast.IsFunctionLike(node) && !ast.IsArrowFunction(node)) || ast.IsClassLike(node) {
		return false
	}
	if node.Kind == ast.KindThisKeyword {
		receiver := sharedmisc.OutermostExpression(node)
		receiverParent := tsx.Parent(receiver)
		if !ast.IsPropertyAccessExpression(receiverParent) || tsx.Unreparse(receiverParent.Expression()) != receiver {
			return true
		}
		property := sharedmisc.OutermostExpression(receiverParent)
		return ast.IsAssignmentTarget(property) || ast.IsDeleteExpression(tsx.Parent(property))
	}
	return tsx.ForEachChildUntil(node, changesReceiverInArrow)
}

// Native may not infer members assigned by a function-style JS constructor. Read a single
// direct assignment only when construction cannot replace or expose its receiver.
// The result is nil where the TS returns undefined.
func assignedConstructorMethod(constructor *ast.Node, method string, typeChecker *checker.Checker) model.FunctionWithBody {
	if constructor.Body() == nil {
		return nil
	}
	var assigned model.FunctionWithBody
	// unsafe returns the TS true, or false for its undefined.
	var unsafe func(node *ast.Node) bool
	unsafe = func(node *ast.Node) bool {
		parent := tsx.Parent(node)
		if ast.IsFunctionLike(node) {
			return ast.IsArrowFunction(node) && changesReceiverInArrow(node)
		}
		if node.Kind == ast.KindThisKeyword {
			if ast.IsBinaryExpression(parent) &&
				parent.AsBinaryExpression().OperatorToken.Kind == ast.KindInstanceOfKeyword &&
				tsx.Unreparse(parent.AsBinaryExpression().Left) == node {
				return false
			}
			if !ast.IsPropertyAccessExpression(parent) || !ast.IsBinaryExpression(tsx.Parent(parent)) {
				return true
			}
			assignment := tsx.Parent(parent)
			if assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken ||
				tsx.Unreparse(assignment.AsBinaryExpression().Left) != parent {
				return true
			}
			if parent.Name().Text() != method {
				return false
			}
			right := tsx.Unreparse(assignment.AsBinaryExpression().Right)
			if assigned != nil ||
				tsx.Parent(tsx.Parent(assignment)) != constructor.Body() ||
				!ormormloop.IsProjectFunction(right) ||
				isGenerator(right) {
				return true
			}
			if changesReceiverInArrow(right.Body()) {
				return true
			}
			assigned = right
		}
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			replacement := tsx.Unreparse(node.Expression())
			if !ast.IsNewExpression(replacement) {
				return true
			}
			var declaration *ast.Node
			if signature := typeChecker.GetResolvedSignature(replacement); signature != nil {
				declaration = signature.Declaration()
			}
			replacementArguments := tsx.Arguments(replacement)
			var firstParameter *ast.Node
			if constructorParameters := tsx.Parameters(constructor); len(constructorParameters) > 0 {
				firstParameter = constructorParameters[0]
			}
			if declaration != constructor ||
				len(replacementArguments) != 1 ||
				stableParameter(tsx.Unreparse(replacementArguments[0]), typeChecker) != firstParameter {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, unsafe)
	}
	if !unsafe(constructor.Body()) {
		return assigned
	}
	return nil
}

// constructedDao returns nil where the TS returns undefined.
func constructedDao(access *ast.Node, typeChecker *checker.Checker) *ast.Node {
	receiver := ast.SkipOuterExpressions(access.Expression(), ast.OEKAll)
	if !ast.IsIdentifier(receiver) {
		return receiver
	}
	binding := collections.UnchangedConstant(receiver, typeChecker)
	if binding == nil {
		return nil
	}
	symbol := sharedmisc.SymbolOf(receiver, typeChecker)
	references, _ := sharedmisc.IdentifiersByName(binding.Scope).Get(receiver.Text())
	for _, reference := range references {
		if reference == binding.Binding.Name() || sharedmisc.SymbolOf(reference, typeChecker) != symbol {
			continue
		}
		value := sharedmisc.OutermostExpression(reference)
		member := tsx.Parent(value)
		if !ast.IsPropertyAccessExpression(member) ||
			tsx.Unreparse(member.Expression()) != value ||
			member.Name().Text() != access.Name().Text() ||
			!ast.IsCallExpression(tsx.Parent(member)) ||
			tsx.Unreparse(tsx.Parent(member).Expression()) != member {
			return nil
		}
	}
	return ast.SkipOuterExpressions(binding.Binding.Initializer(), ast.OEKAll)
}

// constructorWitness is the { declaration, operation } object constructorRead returns.
type constructorWitness struct {
	declaration model.FunctionWithBody
	operation   *ast.Node
}

// The read must be on this exact constructed DAO, which receives the same DB as the cursor.
// The result is nil where the TS returns undefined.
func constructorRead(call *ast.Node, db *ast.Node, typeChecker *checker.Checker) *constructorWitness {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	receiver := constructedDao(callee, typeChecker)
	if receiver == nil || !ast.IsNewExpression(receiver) {
		return nil
	}
	receiverArguments := tsx.Arguments(receiver)
	if len(receiverArguments) != 1 || stableParameter(tsx.Unreparse(receiverArguments[0]), typeChecker) != db {
		return nil
	}
	var constructor *ast.Node
	if signature := typeChecker.GetResolvedSignature(receiver); signature != nil {
		constructor = signature.Declaration()
	}
	if constructor == nil || !ast.IsFunctionDeclaration(constructor) {
		return nil
	}
	declaration := assignedConstructorMethod(constructor, callee.Name().Text(), typeChecker)
	if declaration == nil {
		return nil
	}
	var parameter *ast.Node
	if constructorParameters := tsx.Parameters(constructor); len(constructorParameters) > 0 {
		parameter = constructorParameters[0]
	}

	var read func(node *ast.Node) *ast.Node
	read = func(node *ast.Node) *ast.Node {
		if ast.IsFunctionLike(node) || ast.IsCatchClause(node) {
			return nil
		}
		if ast.IsCallExpression(node) &&
			ast.IsPropertyAccessExpression(tsx.Unreparse(node.Expression())) &&
			tsx.Unreparse(node.Expression()).Name().Text() == "findOne" {
			accessed := tsx.Unreparse(node.Expression())
			source := sourceMongoCollectionDb(tsx.Unreparse(accessed.Expression()), typeChecker)
			if source != nil && stableParameter(source, typeChecker) == parameter && !queryloopsquery.IsMemoised(node, typeChecker, nil) {
				return accessed
			}
		}
		var found *ast.Node
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
			found = read(child)
			return found != nil
		})
		return found
	}
	operation := read(declaration.Body())
	if operation != nil {
		return &constructorWitness{declaration: declaration, operation: operation}
	}
	return nil
}

// LegacyMongoServiceLoop ports legacyMongoServiceLoop. It reads the entry file and manifest, hence the leading
// fileSystem parameter. A nil result is the TS undefined.
func LegacyMongoServiceLoop(fileSystem vfs.FS, call *ast.Node, program *compiler.Program) *LegacyMongoLoop {
	callFile := ast.GetSourceFileOfNode(call)
	if !legacyScriptFile.Test(callFile.FileName()) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return nil
	}
	owner := tsx.FindAncestor(call, ast.IsFunctionLike)
	if owner == nil || (!ast.IsArrowFunction(owner) && !ast.IsFunctionExpression(owner)) {
		return nil
	}
	if ast.IsFunctionExpression(owner) && owner.BodyData().AsteriskToken != nil {
		return nil
	}
	typeChecker := rule.ProgramOf(program).Checker
	db := mongoRowsParameter(owner, typeChecker)
	if db == nil {
		return nil
	}
	witness := constructorRead(call, db, typeChecker)
	if witness == nil {
		return nil
	}
	entry := sharedmisc.PrivateNodeEntry(fileSystem, callFile.FileName())
	if entry == nil {
		return nil
	}
	version, isString := entry.Dependencies.Get("mongodb")
	if hasLegacyMongoDriver(version, isString) && entryDatabaseParameters(fileSystem, entry.File, program).Has(db) {
		return &LegacyMongoLoop{Owner: owner, Declaration: witness.declaration, Operation: witness.operation}
	}
	return nil
}
