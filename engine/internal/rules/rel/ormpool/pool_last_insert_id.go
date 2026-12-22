// Port of lib/performance/orm/pool-last-insert-id.ts.
// mysql-last-insert-id-on-pool: `SELECT LAST_INSERT_ID()` right after an INSERT on a mysql2 pool, a
// Knex instance or a Kysely instance. LAST_INSERT_ID() is per connection and each pool query may check
// out a different one, so the lookup can return another request's ID. Transactions, checked-out
// connections and handles received as parameters can hold one connection, so they are left alone.
package ormpool

import (
	"slices"
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// poolLastInsertIDTrackedLiteral is TrackedLiteral of pool-last-insert-id.ts.
type poolLastInsertIDTrackedLiteral = *ast.Node

const poolLastInsertIDRule = "mysql-last-insert-id-on-pool"

// The character class holds a backtick, which a Go raw string cannot, so the pattern is spliced.
var idQuery = jsre.MustCompile(`^\s*select\s+last_insert_id\s*\(\s*\)(?:\s+(?:as\s+)?[`+"`"+`'"]?\w+[`+"`"+`'"]?)?\s*(?:;\s*)?$`, "i")
var insertText = jsre.MustCompile(`^\s*insert\s`, "i")
var mysql2Queries = map[string]bool{"query": true, "execute": true}
var kyselyExecutes = map[string]bool{"execute": true, "executeTakeFirst": true, "executeTakeFirstOrThrow": true}

type poolLibrary struct {
	packages  []string
	typeNames []string
	insertsOn func(expression *ast.Node, receiverText string, typeChecker *checker.Checker) bool
	hint      string
}

// queryText returns the text and whether TypeScript has one (it returns undefined otherwise).
func queryText(node *ast.Node) (string, bool) {
	var value *ast.Node
	if node != nil {
		value = skipOuterExpressions(node)
	}
	if value != nil && ast.IsTemplateExpression(value) {
		return value.AsTemplateExpression().Head.Text(), true
	}
	return perfanalysis.StringValue(value)
}

// queryTextOrEmpty is `queryText(node) ?? ”`.
func queryTextOrEmpty(node *ast.Node) string {
	text, _ := queryText(node)
	return text
}

func mysql2InsertText(argument *ast.Node, typeChecker *checker.Checker) (string, bool) {
	value := constSqlExpression(argument, typeChecker, nil, nil, nil)
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return queryText(value)
	}
	property, unknown := coresyntaxast.EffectiveProperty(value, "sql", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property != nil && !unknown && ast.IsPropertyAssignment(property) {
		return queryText(constSqlExpression(property.Initializer(), typeChecker, nil, nil, nil))
	}
	return "", false
}

// The method names along `receiver(...).a(...).b(...)` down to the receiver, or false when the
// chain does not start at it.
func chainMethods(expression *ast.Node, receiverText string) ([]string, bool) {
	methods := []string{}
	current := skipOuterExpressions(expression)
	for {
		if nodeText(current) == receiverText {
			return methods, true
		}
		if ast.IsCallExpression(current) {
			current = tsx.Unreparse(current.Expression())
		} else if ast.IsPropertyAccessExpression(current) {
			methods = append(methods, current.Name().Text())
			current = tsx.Unreparse(current.Expression())
		} else {
			return nil, false
		}
	}
}

type propertyWatch struct {
	literal      poolLastInsertIDTrackedLiteral
	selectedPath []string
	readSite     *ast.Node
}

func mayWriteBindingNameBefore(
	name *ast.Node,
	watch propertyWatch,
	typeChecker *checker.Checker,
	visited map[*ast.Node]bool,
) bool {
	if ast.IsIdentifier(name) {
		return mayWritePropertyBefore(name, watch, typeChecker, visited)
	}
	literal, selectedPath, readSite := watch.literal, watch.selectedPath, watch.readSite
	runsBefore := writesBeforeRead(literal, readSite)
	selected := -1
	elements := name.Elements()
	if ast.IsObjectBindingPattern(name) {
		for position, step := range elements {
			if !ast.IsBindingElement(step) {
				continue
			}
			if key, hasKey := coresyntaxast.BindingElementKey(step); hasKey && key == selectedPath[0] {
				selected = position
				break
			}
		}
	}
	for position, element := range elements {
		// An array binding hole is a nameless binding element here and an OmittedExpression in TypeScript.
		if !ast.IsBindingElement(element) || element.Name() == nil {
			continue
		}
		if element.AsBindingElement().DotDotDotToken != nil {
			if len(selectedPath) > 1 &&
				ast.IsIdentifier(element.Name()) &&
				mayWritePropertyBefore(element.Name(), watch, typeChecker, visited) {
				return true
			}
			continue
		}
		key, hasKey := coresyntaxast.BindingElementKey(element)
		if !hasKey {
			if len(selectedPath) > 1 && runsBefore(element) {
				return true
			}
			continue
		}
		if key != selectedPath[0] || len(selectedPath) <= 1 {
			// Destructuring reads left to right: a getter for an earlier key runs first and can rewrite it.
			if coresyntaxast.DeclaresGetter(literal, &key) && selected > position {
				return true
			}
			continue
		}
		if mayWriteBindingNameBefore(
			element.Name(),
			propertyWatch{literal: literal, selectedPath: selectedPath[1:], readSite: readSite},
			typeChecker,
			visited,
		) {
			return true
		}
	}
	return false
}

// mayWritePropertyBefore is mayWritePropertyBefore(binding, watch, checker, visited = new Set()); a nil visited is the
// omitted argument.
func mayWritePropertyBefore(
	binding *ast.Node,
	watch propertyWatch,
	typeChecker *checker.Checker,
	visited map[*ast.Node]bool,
) bool {
	if visited == nil {
		visited = map[*ast.Node]bool{}
	}
	literal, selectedPath, readSite := watch.literal, watch.selectedPath, watch.readSite
	symbol := requestsql.ValueSymbol(binding, typeChecker)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	if declaration == nil || visited[declaration] {
		return false
	}
	visited[declaration] = true
	sourceFile := ast.GetSourceFileOfNode(declaration)
	if sourceFile != ast.GetSourceFileOfNode(readSite) {
		return true
	}
	var declarationName *ast.Node
	if ast.IsVariableDeclaration(declaration) || ast.IsBindingElement(declaration) {
		declarationName = declaration.Name()
	}
	if exportedBinding(declaration) {
		return true
	}
	runsBefore := writesBeforeRead(literal, readSite)
	readValue := sharedmisc.OutermostExpression(readSite)
	sameName, _ := sharedmisc.IdentifiersByName(sourceFile.AsNode()).Get(binding.Text())
	var uses []*ast.Node
	for _, use := range sameName {
		if use != declarationName && requestsql.ValueSymbol(use, typeChecker) == symbol {
			uses = append(uses, use)
		}
	}
	for _, use := range uses {
		value := sharedmisc.OutermostExpression(use)
		if value == readValue {
			continue
		}
		parent := tsx.Parent(value)
		if isMemberAccessOf(parent, value) {
			access := parent
			depth := 0
			for {
				target := sharedmisc.OutermostExpression(access)
				nextParent := tsx.Parent(target)
				if isCallOf(nextParent, target) {
					if runsBefore(nextParent) {
						return true
					}
					break
				}
				key, hasKey := coresyntaxast.StaticMemberName(access)
				keyPointer := optionalKey(key, hasKey)
				matchesKey := matchesSelectedKey(literal, selectedPath[depth], keyPointer, depth)
				// Reading a declared getter or writing a declared setter for another key runs that body, which
				// can rewrite the selected property.
				if dynamicGetterRead(access, keyPointer, target, literal, runsBefore) {
					return true
				}
				if !matchesKey {
					setterWrite := coresyntaxast.DeclaresSetter(literal, keyPointer) && ast.IsAssignmentTarget(target)
					if (coresyntaxast.DeclaresGetter(literal, keyPointer) || setterWrite) && runsBefore(access) {
						return true
					}
					break
				}
				if isAssignmentOrDelete(target, nextParent) {
					if runsBefore(access) {
						return true
					}
					break
				}
				if depth+1 >= len(selectedPath) {
					break
				}
				if isMemberAccessOf(nextParent, target) {
					access = nextParent
					depth++
					continue
				}
				if isCallArgumentOf(nextParent, target) {
					if !preservesProperty(nextParent, target, selectedPath[depth+1], typeChecker, literal) && runsBefore(nextParent) {
						return true
					}
					break
				}
				if isBindingOf(nextParent, target) {
					if mayWriteBindingNameBefore(
						nextParent.Name(),
						propertyWatch{literal: literal, selectedPath: selectedPath[depth+1:], readSite: readSite},
						typeChecker,
						visited,
					) {
						return true
					}
					break
				}
				if isAggregateEscape(nextParent, target, literal) && runsBefore(nextParent) {
					return true
				}
				break
			}
			continue
		}
		if isCallArgumentOf(parent, value) {
			if !preservesProperty(parent, value, selectedPath[0], typeChecker, literal) && runsBefore(parent) {
				return true
			}
			continue
		}
		if (isAggregateEscape(parent, value, literal) && runsBefore(parent)) ||
			(isBindingOf(parent, value) && mayWriteBindingNameBefore(parent.Name(), watch, typeChecker, visited)) {
			return true
		}
	}
	return false
}

func stepIntoBindingElement(step *ast.Node, value *ast.Node, key string) *ast.Node {
	if ast.IsObjectBindingPattern(step.Parent) {
		if !ast.IsObjectLiteralExpression(value) {
			return nil
		}
		property, unknown := coresyntaxast.EffectiveProperty(value, key, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
		if property == nil || unknown {
			return nil
		}
		if ast.IsPropertyAssignment(property) {
			return tsx.Unreparse(property.Initializer())
		}
		if ast.IsShorthandPropertyAssignment(property) {
			return property.Name()
		}
		return nil
	}
	if !ast.IsArrayBindingPattern(step.Parent) || !ast.IsArrayLiteralExpression(value) {
		return nil
	}
	position, err := strconv.Atoi(key)
	items := value.Elements()
	if err != nil || position < 0 || position >= len(items) {
		return nil
	}
	if slices.ContainsFunc(items[:position+1], ast.IsSpreadElement) {
		return nil
	}
	item := items[position]
	if ast.IsOmittedExpression(item) {
		return nil
	}
	return item
}

func bindingElementInitializer(
	declaration *ast.Node,
	typeChecker *checker.Checker,
	selectedPath []string,
	readSite *ast.Node,
	visited map[*ast.Node]bool,
) *ast.Node {
	var steps []*ast.Node
	root := declaration
	for ast.IsBindingElement(root) {
		if root.AsBindingElement().DotDotDotToken != nil {
			return nil
		}
		steps = append(steps, root)
		root = root.Parent.Parent
	}
	if !ast.IsVariableDeclaration(root) || root.Parent.Flags&ast.NodeFlagsConst == 0 || root.Initializer() == nil {
		return nil
	}
	var keys []string
	for index := len(steps) - 1; index >= 0; index-- {
		key, hasKey := coresyntaxast.BindingElementKey(steps[index])
		if !hasKey || key == "" {
			return nil
		}
		keys = append(keys, key)
	}
	current := tsx.Unreparse(root.Initializer())
	for index, keyIndex := len(steps)-1, 0; index >= 0 && current != nil; index, keyIndex = index-1, keyIndex+1 {
		resolved := constSqlExpression(
			current,
			typeChecker,
			slices.Concat(keys[keyIndex:], selectedPath),
			readSite,
			visited,
		)
		if resolved == nil {
			return nil
		}
		current = stepIntoBindingElement(steps[index], resolved, keys[keyIndex])
	}
	return current
}

// constSqlExpression is constSqlExpression(expression, checker, selectedPath = ['sql'], readSite = expression, visited =
// new Set()); a nil selectedPath, readSite or visited is the omitted argument.
func constSqlExpression(
	expression *ast.Node,
	typeChecker *checker.Checker,
	selectedPath []string,
	readSite *ast.Node,
	visited map[*ast.Node]bool,
) *ast.Node {
	if selectedPath == nil {
		selectedPath = []string{"sql"}
	}
	if readSite == nil {
		readSite = expression
	}
	if visited == nil {
		visited = map[*ast.Node]bool{}
	}
	var trackedBindings []*ast.Node
	var value *ast.Node
	if expression != nil {
		value = skipOuterExpressions(expression)
	}
	for value != nil && ast.IsIdentifier(value) && !visited[value] {
		visited[value] = true
		trackedBindings = append(trackedBindings, value)
		if direct := sharedmisc.ConstInitializer(value, typeChecker); direct != nil {
			value = direct
			continue
		}
		symbol := requestsql.ValueSymbol(value, typeChecker)
		var declaration *ast.Node
		if symbol != nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
		if declaration == nil || !ast.IsBindingElement(declaration) {
			break
		}
		site := readSite
		if site == nil {
			site = declaration.Name()
		}
		value = bindingElementInitializer(declaration, typeChecker, selectedPath, site, visited)
	}
	if value != nil &&
		(ast.IsObjectLiteralExpression(value) || ast.IsArrayLiteralExpression(value)) &&
		readSite != nil {
		for _, binding := range trackedBindings {
			if mayWritePropertyBefore(binding, propertyWatch{literal: value, selectedPath: selectedPath, readSite: readSite}, typeChecker, nil) {
				return nil
			}
		}
	}
	return value
}

func mysql2Insert(expression *ast.Node, receiverText string, typeChecker *checker.Checker) bool {
	call := skipOuterExpressions(expression)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return false
	}
	callee := tsx.Unreparse(call.Expression())
	name, receiver := callee.Name(), tsx.Unreparse(callee.Expression())
	if !mysql2Queries[name.Text()] || nodeText(receiver) != receiverText {
		return false
	}
	text, _ := mysql2InsertText(astkit.Argument(call, 0), typeChecker)
	return insertText.Test(text)
}

type poolLibraries struct {
	mysql2 *poolLibrary
	knex   *poolLibrary
	kysely *poolLibrary
}

var libraries = poolLibraries{
	mysql2: &poolLibrary{
		packages:  []string{"mysql2"},
		typeNames: []string{"Pool", "PoolNamespace"},
		insertsOn: mysql2Insert,
		hint:      "read `insertId` from the INSERT result (`const [result] = await pool.query(...)`)",
	},
	knex: &poolLibrary{
		packages:  []string{"knex"},
		typeNames: []string{"Knex"},
		insertsOn: func(expression *ast.Node, receiverText string, _ *checker.Checker) bool {
			methods, ok := chainMethods(expression, receiverText)
			if !ok {
				return false
			}
			if slices.Contains(methods, "insert") {
				return true
			}
			call := skipOuterExpressions(expression)
			return len(methods) == 1 &&
				methods[0] == "raw" &&
				ast.IsCallExpression(call) &&
				insertText.Test(queryTextOrEmpty(astkit.Argument(call, 0)))
		},
		hint: "on MySQL, Knex `insert()` already resolves to the new ID (`const [id] = await knex(table).insert(row)`)",
	},
	kysely: &poolLibrary{
		packages:  []string{"kysely"},
		typeNames: []string{"Kysely"},
		insertsOn: func(expression *ast.Node, receiverText string, _ *checker.Checker) bool {
			methods, ok := chainMethods(expression, receiverText)
			return ok && slices.Contains(methods, "insertInto") && len(methods) > 0 && kyselyExecutes[methods[0]]
		},
		hint: "read `insertId` from `executeTakeFirst()` on the insert",
	},
}

// The ID lookup's receiver and library: `pool.query(text)`, `knex.raw(text)` or
// sql`text`.execute(db). A nil library is the TypeScript undefined.
func idLookup(call *ast.Node, context *rule.Context) (receiver *ast.Node, library *poolLibrary) {
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || len(tsx.Arguments(call)) < 1 {
		return nil, nil
	}
	target := skipOuterExpressions(callee.Expression())
	if ast.IsTaggedTemplateExpression(target) {
		template, _ := perfanalysis.StringValue(target.AsTaggedTemplateExpression().Template)
		if callee.Name().Text() != "execute" || !idQuery.Test(template) {
			return nil, nil
		}
		tag := tsx.Unreparse(target.AsTaggedTemplateExpression().Tag)
		symbol := perfanalysis.ResolvedSymbol(tag, context.Checker)
		fromKysely := symbol != nil && symbol.Name == "sql" && perfanalysis.DeclaredInPackage(context.FS(), tag, context.Checker, []string{"kysely"})
		if fromKysely {
			return astkit.Argument(call, 0), libraries.kysely
		}
		return nil, nil
	}
	if !idQuery.Test(queryTextOrEmpty(astkit.Argument(call, 0))) {
		return nil, nil
	}
	if callee.Name().Text() == "raw" {
		return target, libraries.knex
	}
	if mysql2Queries[callee.Name().Text()] {
		return target, libraries.mysql2
	}
	return nil, nil
}

func awaitedOf(statement *ast.Node) *ast.Node {
	var expression *ast.Node
	if statement != nil && ast.IsExpressionStatement(statement) {
		expression = statement.Expression()
	} else if statement != nil && ast.IsVariableStatement(statement) {
		declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 1 {
			expression = declarations[0].Initializer()
		}
	}
	var awaited *ast.Node
	if expression != nil {
		awaited = skipOuterExpressions(expression)
	}
	if awaited != nil && ast.IsAwaitExpression(awaited) {
		return tsx.Unreparse(awaited.Expression())
	}
	return nil
}

// The statement whose whole value is `await call`.
func statementAwaiting(call *ast.Node) *ast.Node {
	awaited := tsx.Parent(call)
	if !ast.IsAwaitExpression(awaited) {
		return nil
	}
	holder := tsx.Parent(awaited)
	if ast.IsVariableDeclaration(holder) {
		holder = holder.Parent.Parent
	}
	if !ast.IsExpressionStatement(holder) && !ast.IsVariableStatement(holder) {
		return nil
	}
	if awaitedOf(holder) == tsx.Unreparse(call) {
		return holder
	}
	return nil
}

// A parameter can hold one connection even when typed as the pool: a callback handle
// (`db.connection().execute(async (db) => ...)`) or a transaction passed to a helper typed `Knex` or
// `Kysely`, which their transactions extend.
func isParameter(receiver *ast.Node, typeChecker *checker.Checker) bool {
	current := receiver
	seen := map[*ast.Node]bool{}
	for current != nil && ast.IsIdentifier(current) && !seen[current] {
		seen[current] = true
		symbol := perfanalysis.ResolvedSymbol(current, typeChecker)
		if symbol != nil && symbol.ValueDeclaration != nil && enclosingBinding(symbol.ValueDeclaration).Kind == ast.KindParameter {
			return true
		}
		current = sharedmisc.ConstInitializer(current, typeChecker)
	}
	return false
}

func isCallbackType(candidate *checker.Type, typeChecker *checker.Checker) bool {
	if candidate.IsUnion() {
		return slices.ContainsFunc(candidate.Types(), func(member *checker.Type) bool { return isCallbackType(member, typeChecker) })
	}
	return len(typeChecker.GetCallSignatures(candidate)) > 0
}

func enclosingBinding(binding *ast.Node) *ast.Node {
	for ast.IsBindingElement(binding) {
		binding = binding.Parent.Parent
	}
	return binding
}

func mysqlCallbackArgument(callback *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.OutermostExpression(callback)
	if ast.IsCallExpression(tsx.Parent(value)) {
		return value
	}
	declaration := tsx.Parent(value)
	if ast.IsFunctionDeclaration(callback) {
		declaration = callback
	}
	if ast.IsVariableDeclaration(declaration) {
		if declaration.Initializer() == nil || !isSlot(declaration.Initializer(), value) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
			return nil
		}
	} else if !ast.IsFunctionDeclaration(declaration) {
		return nil
	}
	name := declaration.Name()
	if name == nil || !ast.IsIdentifier(name) || ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return nil
	}
	symbol := requestsql.ValueSymbol(name, typeChecker)
	if symbol == nil {
		return nil
	}
	sameName, _ := sharedmisc.IdentifiersByName(ast.GetSourceFileOfNode(name).AsNode()).Get(name.Text())
	var references []*ast.Node
	for _, reference := range sameName {
		if reference != name && requestsql.ValueSymbol(reference, typeChecker) == symbol {
			references = append(references, reference)
		}
	}
	if len(references) == 1 && tsx.FindAncestor(references[0], func(ancestor *ast.Node) bool { return ancestor == callback }) == nil {
		return sharedmisc.OutermostExpression(references[0])
	}
	return nil
}

func mysqlCallbackQuery(callback *ast.Node, binding *ast.Node, typeChecker *checker.Checker) *ast.Node {
	argument := mysqlCallbackArgument(callback, typeChecker)
	if argument == nil {
		return nil
	}
	query := tsx.Parent(argument)
	if !ast.IsCallExpression(query) {
		return nil
	}
	arguments := tsx.Arguments(query)
	if len(arguments) == 0 || !isSlot(arguments[len(arguments)-1], argument) {
		return nil
	}
	callee := tsx.Unreparse(query.Expression())
	if !ast.IsPropertyAccessExpression(callee) || !mysql2Queries[callee.Name().Text()] {
		return nil
	}
	calleeSymbol := perfanalysis.ResolvedSymbol(tsx.Unreparse(callee.Expression()), typeChecker)
	if calleeSymbol == nil || calleeSymbol.ValueDeclaration != binding {
		return nil
	}
	signature := typeChecker.GetResolvedSignature(query)
	var overload *ast.Node
	if signature != nil {
		overload = signature.Declaration()
	}
	if overload == nil ||
		(overload.Kind != ast.KindMethodSignature && !ast.IsMethodDeclaration(overload) && !ast.IsCallSignatureDeclaration(overload)) {
		return nil
	}
	parameters := tsx.Parameters(overload)
	if len(arguments)-1 >= len(parameters) {
		return nil
	}
	callbackType := tsx.DeclaredType(parameters[len(arguments)-1])
	if callbackType != nil && isCallbackType(typeChecker.GetTypeAtLocation(callbackType), typeChecker) {
		return query
	}
	return nil
}

func enclosingExecutedFunction(location *ast.Node) *ast.Node {
	for child, parent := location, tsx.Parent(location); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			return parent
		}
		if ast.IsPropertyDeclaration(parent) &&
			parent.Initializer() != nil && isSlot(parent.Initializer(), child) &&
			ast.GetCombinedModifierFlags(parent)&ast.ModifierFlagsStatic == 0 &&
			coresyntaxast.ImmediateInvocation(tsx.Parent(parent)) == nil {
			return nil
		}
	}
	return nil
}

// Cross only immediately invoked functions or proven callbacks on the same pool. An ordinary
// nested function or a callback passed to opaque code might never run.
func insideMysqlInsertCallback(call *ast.Node, receiver *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(receiver) {
		return false
	}
	receiverSymbol := perfanalysis.ResolvedSymbol(receiver, typeChecker)
	if receiverSymbol == nil || receiverSymbol.ValueDeclaration == nil {
		return false
	}
	binding := receiverSymbol.ValueDeclaration
	declaration := enclosingBinding(binding)
	if !ast.IsVariableDeclaration(declaration) || declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
		return false
	}

	current := call
	visited := map[*ast.Node]bool{}
	for {
		callback := enclosingExecutedFunction(current)
		if callback == nil ||
			(!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) && !ast.IsFunctionDeclaration(callback)) ||
			callback.BodyData().AsteriskToken != nil ||
			visited[callback] {
			return false
		}
		visited[callback] = true
		if invoked := coresyntaxast.ImmediateInvocation(callback); invoked != nil {
			current = invoked
			continue
		}
		query := mysqlCallbackQuery(callback, binding, typeChecker)
		if query == nil {
			return false
		}
		if mysql2Insert(query, receiver.Text(), typeChecker) {
			return true
		}
		current = query
	}
}

// Check is `check` of pool-last-insert-id.ts.
func Check(call *ast.Node, context *rule.Context) {
	receiver, library := idLookup(call, context)
	if library == nil || !ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression())) {
		return
	}
	handle := skipOuterExpressions(receiver)
	if !isPackageType(context, receiver, library.packages, library.typeNames) || isParameter(handle, context.Checker) {
		return
	}
	callback := library == libraries.mysql2 && insideMysqlInsertCallback(call, handle, context.Checker)
	if !callback {
		statement := statementAwaiting(call)
		if statement == nil || !ast.IsBlock(tsx.Parent(statement)) {
			return
		}
		siblings := tsx.Statements(tsx.Parent(statement))
		var previous *ast.Node
		if index := slices.Index(siblings, statement) - 1; index >= 0 && index < len(siblings) {
			previous = awaitedOf(siblings[index])
		}
		if previous == nil || !library.insertsOn(previous, nodeText(handle), context.Checker) {
			return
		}
	}
	hint := library.hint
	if callback {
		hint = "read `insertId` from the INSERT callback result"
	}
	context.Report(
		tsx.Unreparse(call.Expression()).Name(),
		poolLastInsertIDRule,
		"SELECT LAST_INSERT_ID() is per connection, and this pool can run it on a different connection than the INSERT before it, returning another insert's ID. Instead, "+hint+".",
		"",
		nil,
	)
}
