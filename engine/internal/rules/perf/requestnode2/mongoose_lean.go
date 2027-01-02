package requestnode2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestwebhook"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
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

func requiresMongoose(statement *ast.Node, typeChecker *checker.Checker) bool {
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		if module, ok := requestnode.RequiredModuleOf(declaration, typeChecker); ok && module == mongooseModule {
			return true
		}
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
		if ast.IsVariableStatement(statement) && requiresMongoose(statement, typeChecker) {
			return true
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
	firstArg := astkit.Argument(call, 0)
	return firstArg == nil || (!ast.IsArrowFunction(firstArg) && !ast.IsFunctionExpression(firstArg))
}

type leanSetting uint8

const (
	leanUnspecified leanSetting = iota
	leanEnabled
	leanDisabled
	leanUnknown
)

func leanArgument(expression *ast.Node, typeChecker *checker.Checker, depth int) leanSetting {
	value := sharedmisc.UnwrapExpression(expression)
	if typeChecker != nil && depth < maxOptionsDepth && ast.IsIdentifier(value) {
		if initializer := sharedmisc.ConstInitializer(value, typeChecker); initializer != nil {
			return leanArgument(initializer, typeChecker, depth+1)
		}
	}
	if value.Kind == ast.KindTrueKeyword || ast.IsObjectLiteralExpression(value) {
		return leanEnabled
	}
	if value.Kind == ast.KindFalseKeyword {
		return leanDisabled
	}
	return leanUnknown
}

// An absent option preserves an earlier mode. An unknown override prevents proving hydration.
func readLeanOption(expression *ast.Node, typeChecker *checker.Checker, depth int) leanSetting {
	if expression == nil {
		return leanUnspecified
	}
	if depth >= maxOptionsDepth {
		return leanUnknown
	}
	options := sharedmisc.UnwrapExpression(expression)
	if typeChecker != nil && ast.IsIdentifier(options) {
		literal := sharedmisc.ConstInitializer(options, typeChecker)
		if literal == nil || !ast.IsObjectLiteralExpression(literal) ||
			requestnode.MayWriteLimit(literal, options, []string{leanOption}, []string{leanOption}, typeChecker) {
			return leanUnknown
		}
		options = literal
	}
	if !ast.IsObjectLiteralExpression(options) {
		return leanUnknown
	}
	properties := options.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsSpreadAssignment(property) {
			if spreadLean := readLeanOption(tsx.Unreparse(property.Expression()), typeChecker, depth+1); spreadLean != leanUnspecified {
				return spreadLean
			}
			continue
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), typeChecker)
		if !known && property.Name() != nil && ast.IsComputedPropertyName(property.Name()) {
			return leanUnknown
		}
		if name == leanOption {
			if ast.IsPropertyAssignment(property) {
				return leanArgument(tsx.Unreparse(property.Initializer()), typeChecker, 0)
			}
			if ast.IsShorthandPropertyAssignment(property) {
				return leanArgument(property.Name(), typeChecker, 0)
			}
			return leanUnknown
		}
	}
	return leanUnspecified
}

func mongooseQueryChain(call *ast.Node, typeChecker *checker.Checker, modelRead bool) (*ast.Node, leanSetting) {
	current := call
	mode := leanUnspecified
	// The second model argument is projection, even for an object with a field named "lean".
	if modelRead {
		mode = readLeanOption(astkit.Argument(call, 2), typeChecker, 0)
	}
	for parent := tsx.Parent(current); parent != nil; parent = tsx.Parent(current) {
		if ast.IsParenthesizedExpression(parent) {
			current = parent
			continue
		}
		if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != current {
			break
		}
		nextCall := tsx.Parent(parent)
		if nextCall == nil || !ast.IsCallExpression(nextCall) || tsx.Unreparse(nextCall.Expression()) != parent {
			break
		}
		method := parent.Name().Text()
		if method == leanOption {
			mode = leanEnabled
			if argument := astkit.Argument(nextCall, 0); argument != nil {
				mode = leanArgument(argument, typeChecker, 0)
			}
		}
		if method == "setOptions" {
			if override := readLeanOption(astkit.Argument(nextCall, 0), typeChecker, 0); override != leanUnspecified {
				mode = override
			}
		}
		if !mongooseQueryModifier(method) {
			break
		}
		current = nextCall
	}
	return current, mode
}

// HydratedMongooseRead returns the last query call only when no modifier can turn hydration off.
func HydratedMongooseRead(call *ast.Node, typeChecker *checker.Checker) *ast.Node {
	query, mode := mongooseQueryChain(call, typeChecker, true)
	if mode == leanEnabled || mode == leanUnknown {
		return nil
	}
	return query
}

func unwrapQueryChain(call *ast.Node, typeChecker *checker.Checker, modelRead bool) (*ast.Node, bool) {
	outer, mode := mongooseQueryChain(call, typeChecker, modelRead)
	for parent := tsx.Parent(outer); parent != nil && (ast.IsAwaitExpression(parent) || ast.IsParenthesizedExpression(parent)); parent = tsx.Parent(outer) {
		outer = parent
	}
	return outer, mode == leanEnabled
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

func hydratingRepositoryRead(declarations []*ast.Node, context *rule.Context) *ast.Node {
	var implementation *ast.Node
	for _, declaration := range declarations {
		if ast.IsMethodDeclaration(declaration) && declaration.Body() != nil {
			implementation = declaration
			break
		}
	}
	if implementation == nil {
		return nil
	}
	sourceFile := ast.GetSourceFileOfNode(implementation)
	var read *ast.Node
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
					read = node
					return true
				}
			}
		}
		return tsx.ForEachChildUntil(node, findRead)
	}
	tsx.ForEachChildUntil(implementation.Body(), findRead)
	return read
}

func onlyOptionReadsBefore(binding, member *ast.Node, typeChecker *checker.Checker) bool {
	for _, use := range requestnode.BindingUses(binding, typeChecker) {
		if use.Pos() >= member.Pos() {
			continue
		}
		parent := use.Parent
		if ast.IsVariableDeclaration(parent) && ast.IsObjectBindingPattern(parent.Name()) && parent.Initializer() == use {
			continue
		}
		if ast.IsPropertyAccessExpression(parent) && parent.Expression() == use && ast.IsIfStatement(parent.Parent) {
			continue
		}
		return false
	}
	return true
}

// An omitted parameter defaulted to {} cannot supply a query option or a callback.
// Also recognise a rest binding copied from that default before the query.
func omittedOptions(member, call, owner *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(member) || !ast.IsIdentifier(member.Expression()) {
		return false
	}
	declarations := perfanalysis.SymbolDeclarations(member.Expression(), typeChecker)
	if len(declarations) != 1 {
		return false
	}
	binding := declarations[0]
	if ast.IsBindingElement(binding) && binding.AsBindingElement().DotDotDotToken != nil {
		rest := binding.Parent.Parent
		if !ast.IsVariableDeclaration(rest) || !ast.IsIdentifier(rest.Initializer()) {
			return false
		}
		declarations = perfanalysis.SymbolDeclarations(rest.Initializer(), typeChecker)
		if len(declarations) != 1 || !onlyOptionReadsBefore(binding, member, typeChecker) {
			return false
		}
		binding = declarations[0]
	}
	index := slices.Index(tsx.Parameters(owner), binding)
	if index < len(tsx.Arguments(call)) || !ast.IsObjectLiteralExpression(binding.Initializer()) || len(binding.Initializer().Properties()) != 0 {
		return false
	}
	return onlyOptionReadsBefore(binding, member, typeChecker)
}

func queryIsOnlyAwaited(query, call, owner *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsAwaitExpression(query) {
		return true
	}
	binding := requestwebhook.InitializedVariable(query)
	if binding == nil {
		return false
	}
	awaits := 0
	for _, use := range requestnode.BindingUses(binding, typeChecker) {
		if ast.IsAwaitExpression(use.Parent) {
			awaits++
			continue
		}
		if ast.IsPropertyAccessExpression(use.Parent) && use.Parent.Name().Text() == "session" &&
			ast.IsCallExpression(use.Parent.Parent) && ast.IsExpressionStatement(use.Parent.Parent.Parent) {
			continue
		}
		guard := tsx.FindAncestor(use, ast.IsIfStatement)
		if guard == nil || !omittedOptions(guard.AsIfStatement().Expression, call, owner, typeChecker) {
			return false
		}
		then := guard.AsIfStatement().ThenStatement
		if use.Pos() < then.Pos() || use.End() > then.End() {
			return false
		}
	}
	return awaits == 1
}

// A repository that explicitly uses conversion options, schema getters or a
// transform may depend on hydration even if no other document methods are used.
func customConversion(node *ast.Node) bool {
	if ast.IsCallExpression(node) {
		method, _ := perfanalysis.CalleeName(node)
		if method == "toObject" && len(tsx.Arguments(node)) != 0 {
			return true
		}
	}
	if ast.IsPropertyAssignment(node) || ast.IsMethodDeclaration(node) {
		key, _ := coresyntaxast.StaticPropertyName(node.Name(), nil)
		if key == "getters" || key == "transform" {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, customConversion)
}

func plainObjectRead(call, read *ast.Node, context *rule.Context) bool {
	typeChecker := context.Checker
	owner := tsx.FindAncestor(read, ast.IsMethodDeclaration)
	if owner == nil || slices.ContainsFunc(tsx.Arguments(call), ast.IsSpreadElement) {
		return false
	}
	callee := sharedmisc.UnwrapExpression(read.Expression())
	if !perfanalysis.DeclaredInPackage(context.FS(), callee, typeChecker, []string{mongooseModule}) {
		return false
	}
	outer, _ := unwrapQueryChain(read, typeChecker, true)
	if tsx.FindAncestor(outer, ast.IsBlock) != owner.Body() || !queryIsOnlyAwaited(outer, call, owner, typeChecker) {
		return false
	}
	options := astkit.Argument(read, 2)
	if options != nil && !omittedOptions(options, call, owner, typeChecker) {
		return false
	}
	for node := read; node != outer; node = node.Parent {
		if ast.IsPropertyAccessExpression(node) && node.Name().Text() != "read" && node.Name().Text() != "exec" {
			return false
		}
	}
	file := ast.GetSourceFileOfNode(read)
	return !modelUsesVirtuals(callee, file, context) && !inFile(context, customConversions, file, customConversion) &&
		leanKeepsOutput(callee.Expression(), context)
}

// The walks below cover a whole file and every read in it asks the same question.
var (
	schemaVirtualFiles = rule.NewKey[map[*ast.SourceFile]bool](unitID + ".schemaVirtuals")
	customConversions  = rule.NewKey[map[*ast.SourceFile]bool](unitID + ".customConversion")
)

func inFile(context *rule.Context, key *rule.Key[map[*ast.SourceFile]bool], file *ast.SourceFile, holds func(*ast.Node) bool) bool {
	known := key.InProgram(context.Program, func() map[*ast.SourceFile]bool { return map[*ast.SourceFile]bool{} })
	answer, ok := known[file]
	if !ok {
		answer = holds(file.AsNode())
		known[file] = answer
	}
	return answer
}

func hasSchemaVirtuals(root *ast.Node) bool {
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
	return visit(root)
}

func modelUsesVirtuals(callee *ast.Node, sourceFile *ast.SourceFile, context *rule.Context) bool {
	typeChecker := context.Checker
	if inFile(context, schemaVirtualFiles, sourceFile, hasSchemaVirtuals) {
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
			if inFile(context, schemaVirtualFiles, file, hasSchemaVirtuals) {
				return true
			}
		}
		if ast.IsVariableDeclaration(declaration) && declaration.Initializer() != nil {
			requestwebhook.QueueReferencedDeclarations(tsx.Unreparse(declaration.Initializer()), typeChecker, checkedFiles, &queue)
		}
	}
	return false
}

func importedDocument(name *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(name) {
		return false
	}
	binding := coresyntaxast.ResolveImportedBinding(name, typeChecker, nil)
	return binding != nil && binding.Module == mongooseModule && binding.Exported != nil &&
		(*binding.Exported == "Document" || *binding.Exported == "HydratedDocument")
}

func mongooseResultType(result *ast.Node) *ast.Node {
	if ast.IsTypeReferenceNode(result) && ast.IsIdentifier(result.AsTypeReferenceNode().TypeName) &&
		result.AsTypeReferenceNode().TypeName.Text() == "Promise" && len(result.TypeArguments()) == 1 {
		result = result.TypeArguments()[0]
	}
	if ast.IsUnionTypeNode(result) {
		var concrete *ast.Node
		for _, member := range result.AsUnionTypeNode().Types.Nodes {
			if member.Kind == ast.KindUndefinedKeyword || (ast.IsLiteralTypeNode(member) && member.AsLiteralTypeNode().Literal.Kind == ast.KindNullKeyword) {
				continue
			}
			if concrete != nil {
				return nil
			}
			concrete = member
		}
		return concrete
	}
	return result
}

// A Document suffix alone does not establish that an interface needs Mongoose methods.
func hydratedReturn(annotation *ast.Node, typeChecker *checker.Checker) bool {
	if annotation == nil {
		return false
	}
	result := mongooseResultType(annotation)
	if result == nil || !ast.IsTypeReferenceNode(result) {
		return false
	}
	name := result.AsTypeReferenceNode().TypeName
	if importedDocument(name, typeChecker) {
		return true
	}
	declarations := perfanalysis.SymbolDeclarations(name, typeChecker)
	if len(declarations) != 1 || !ast.IsInterfaceDeclaration(declarations[0]) {
		return false
	}
	for _, base := range ast.GetExtendsHeritageClauseElements(declarations[0]) {
		if importedDocument(base.Expression(), typeChecker) {
			return true
		}
	}
	return false
}

func usesQueryBuilder(reference *ast.Node, typeChecker *checker.Checker) bool {
	query := reference.Parent
	if !ast.IsCallExpression(query) || query.Expression() != reference {
		return false
	}
	member := query.Parent
	if ast.IsNewExpression(member) && ast.IsIdentifier(member.Expression()) && strings.HasSuffix(member.Expression().Text(), "QueryBuilder") {
		return astkit.Argument(member, 0) == query && ast.IsPropertyAccessExpression(member.Parent) && member.Parent.Name().Text() == "query"
	}
	if !ast.IsPropertyAccessExpression(member) || member.Expression() != query || !ast.IsCallExpression(member.Parent) || member.Parent.Expression() != member {
		return false
	}
	if method := member.Name().Text(); method == "getFilter" || method == "countDocuments" {
		return true
	}
	// A later lean(false) or setOptions call can restore hydration.
	_, hasLean := unwrapQueryChain(query, typeChecker, false)
	return hasLean
}

func queryFactory(callback *ast.Node, typeChecker *checker.Checker) bool {
	invocation := callback.Parent
	if !ast.IsCallExpression(invocation) {
		return false
	}
	position := slices.Index(tsx.Arguments(invocation), callback)
	declarations := perfanalysis.SymbolDeclarations(invocation.Expression(), typeChecker)
	if position < 0 || len(declarations) != 1 || !ast.IsFunctionLikeDeclaration(declarations[0]) || declarations[0].Body() == nil {
		return false
	}
	parameters := tsx.Parameters(declarations[0])
	if position >= len(parameters) {
		return false
	}
	uses := requestnode.BindingUses(parameters[position], typeChecker)
	for _, use := range uses {
		if !usesQueryBuilder(use, typeChecker) {
			return false
		}
	}
	return len(uses) > 0
}

func schemaStaticQuery(owner, callee *ast.Node) bool {
	assignment := owner.Parent
	if callee.Expression().Kind != ast.KindThisKeyword || !ast.IsFunctionExpression(owner) ||
		!ast.IsBinaryExpression(assignment) || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return false
	}
	target := assignment.AsBinaryExpression().Left
	return ast.IsPropertyAccessExpression(target) && ast.IsPropertyAccessExpression(target.Expression()) && target.Expression().Name().Text() == "statics"
}

func mongooseReadContext(callee, outer, declaration *ast.Node, typeChecker *checker.Checker) string {
	owner := tsx.FindAncestor(outer, ast.IsFunctionLikeDeclaration)
	if owner == nil {
		return ""
	}
	direct := ast.IsReturnStatement(outer.Parent) || owner.Body() == outer
	returnsLocal := func() bool {
		return declaration != nil && slices.ContainsFunc(requestnode.BindingUses(declaration, typeChecker), func(use *ast.Node) bool {
			return ast.IsReturnStatement(use.Parent) && tsx.FindAncestor(use, ast.IsFunctionLikeDeclaration) == owner
		})
	}
	if hydratedReturn(tsx.DeclaredType(owner), typeChecker) && (direct || returnsLocal()) {
		return "The return type promises a Mongoose document. Confirm callers can accept plain objects before changing the contract."
	}
	// Async functions assimilate Mongoose thenables, so their callers cannot refine the query.
	if !direct || tsx.HasModifier(owner, ast.KindAsyncKeyword) || !ast.IsCallExpression(outer) ||
		!ast.IsPropertyAccessExpression(outer.Expression()) || outer.Expression().Name().Text() == "exec" {
		return ""
	}
	if queryFactory(owner, typeChecker) {
		return "The callback supplies a query builder. Check hydration where the query executes."
	}
	if schemaStaticQuery(owner, callee) {
		return "The schema static returns an unexecuted query. Check how callers configure it and whether they use document methods."
	}
	return ""
}

var mongooseImports = rule.NewKey[bool](unitID + ".mongooseImport")

func checkMongooseMissingLean(call *ast.Node, sourceFile *ast.SourceFile, context *rule.Context) {
	callee := ast.SkipOuterExpressions(tsx.Unreparse(call.Expression()), ast.OEKAll)
	if !ast.IsPropertyAccessExpression(callee) || !mongooseFindMethod(callee.Name().Text()) {
		return
	}
	typeChecker := context.Checker
	// A confirmed repository read requires a Mongoose import in the caller.
	importsMongoose := func() bool {
		return mongooseImports.InFile(context, func() bool { return hasMongooseImport(sourceFile, typeChecker) })
	}
	onlyProof := context.Scan.ProofOnly("mongoose-missing-lean")
	if onlyProof && !importsMongoose() {
		return
	}
	declarations := perfanalysis.SymbolDeclarations(callee, typeChecker)
	modelRead := isModelRead(call, callee, sourceFile, context, declarations)
	if onlyProof && modelRead {
		return
	}
	var repositoryRead *ast.Node
	if !modelRead {
		if !importsMongoose() {
			return
		}
		repositoryRead = hydratingRepositoryRead(declarations, context)
		if repositoryRead == nil {
			return
		}
	}
	if modelUsesVirtuals(callee, sourceFile, context) {
		return
	}
	outer, hasLean := unwrapQueryChain(call, typeChecker, modelRead)
	if hasLean {
		return
	}
	isArrayRead := callee.Name().Text() == "find"
	declaration := requestwebhook.InitializedVariable(outer)
	if requestwebhook.IsDirectReadReturnOrSerialize(outer) || (declaration != nil && requestwebhook.IsVariableReturnedOrSerialized(declaration, typeChecker, isArrayRead)) {
		reason := mongooseReadContext(callee, outer, declaration, typeChecker)
		var details *rule.Object
		if reason == "" && repositoryRead != nil && plainObjectRead(call, repositoryRead, context) {
			details = rule.NewObject().Set("confidence", "confirmed").Set("confidenceReason", evidence.HydratedProjection)
		} else if onlyProof {
			return
		} else if reason == "" && repositoryRead != nil {
			reason = "Review the query inside the repository before changing hydration. The wrapper converts documents with toObject(), which may apply custom serialization."
		}
		context.Report(call, "mongoose-missing-lean", "Mongoose read query is returned or serialized without .lean(), paying full Document hydration overhead.", reason, details)
	}
}
