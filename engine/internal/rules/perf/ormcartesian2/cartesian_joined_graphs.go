// orm-cartesian-include for MikroORM and Objection. A MikroORM `populate` under the joined load
// strategy and an Objection `withGraphJoined` expression load every relation with SQL joins in one
// query, so two sibling collections multiply each other's rows. Only sibling collections count: a
// collection nested under another one repeats the parent columns but does not multiply. Relation
// cardinality comes from the entity metadata: MikroORM relation decorators and Objection
// `relationMappings`.
package ormcartesian2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const cartesianJoinedGraphsRuleID = "orm-cartesian-include"
const minSiblingCollections = 2
const objection = "objection"
const mikroOrmMongoDB = "@mikro-orm/mongodb"
const maxObjectionRelationTextLength = 4096

// Where the options object sits for `em.<method>(Entity, ...)`; a repository call takes one
// argument fewer because the entity is the repository's.
func mikroOrmOptionsIndex(method string) (int, bool) {
	switch method {
	case "find", "findOne", "findOneOrFail", "findAndCount":
		return 2, true
	case "findAll":
		return 1, true
	}
	return 0, false
}

const joinedStrategy = "joined"
const joinedMember = "JOINED"

// One token of an Objection relation expression: a name, or one of `.`, `,`, `[` and `]`.
var relationToken = jsre.MustCompile(`\s*([\w$]+|[.,[\]])\s*`, "y")

// Modifier lists (`pets(onlyDogs)`) and aliases (`children as kids`) do not change what is joined.
var relationDecorations = jsre.MustCompile(`\([^)]*\)|\s+as\s+[\w$]+`, "gi")
var relationName = jsre.MustCompile(`^[\w$]+$`, "")

const mikroOrmMessage = "This query populates two collection relations with the joined strategy, so the SQL returns one row per combination of their items and the result grows as the product of the two sizes. Load the second collection in its own query (set `strategy: 'select-in'` or `'balanced'`)."
const objectionMessage = "This `withGraphJoined` expression joins two collection relations in one SQL statement, so it returns one row per combination of their items and the result grows as the product of the two sizes. Load the second collection in its own query (use `withGraphFetched` for the collections)."

// Whether a relation holds a list, and the class it points at.
type cartesianJoinedGraphsRelation struct {
	isCollection bool
	targetSymbol *ast.Symbol
}

type relationLookup func(classSymbol *ast.Symbol, name string) *cartesianJoinedGraphsRelation

// True when two sibling branches at some level each load a collection.
func joinsSiblingCollections(classSymbol *ast.Symbol, tree *relationTreeNode, lookup relationLookup) (hasCollection, multiplies bool) {
	branches := 0
	tree.Each(func(name string, subtree *relationTreeNode) {
		relation := lookup(classSymbol, name)
		if relation == nil {
			return
		}
		nestedCollection, nestedMultiplies := joinsSiblingCollections(relation.targetSymbol, subtree, lookup)
		multiplies = multiplies || nestedMultiplies
		if relation.isCollection || nestedCollection {
			branches++
		}
	})
	return branches > 0, multiplies || branches >= minSiblingCollections
}

func memberNamed(classSymbol *ast.Symbol, name string, typeChecker *checker.Checker) *ast.Node {
	visited := make(map[*ast.Symbol]bool)
	current := classSymbol
	for current != nil && !visited[current] {
		visited[current] = true
		var declaration *ast.Node
		for _, candidate := range current.Declarations {
			if ast.IsClassLike(candidate) {
				declaration = candidate
				break
			}
		}
		if declaration == nil {
			return nil
		}
		for _, candidate := range declaration.Members() {
			candidateName, ok := perfanalysis.PropertyName(candidate)
			if !ok || candidateName != name || ast.HasSyntacticModifier(candidate, ast.ModifierFlagsStatic) {
				continue
			}
			if ast.IsPropertyDeclaration(candidate) {
				return candidate
			}
			return nil
		}
		base := ast.GetExtendsHeritageClauseElement(declaration)
		if base == nil {
			return nil
		}
		current = classSymbolOf(tsx.Unreparse(base.Expression()), typeChecker)
	}
	return nil
}

// Keep traversal bounded and skip names reserved by plain-object relation trees.
const maxRelationDepth = 32

func unsafeRelationKey(name string) bool {
	switch name {
	case "prototype", "constructor", "__defineGetter__", "__defineSetter__", "hasOwnProperty",
		"__lookupGetter__", "__lookupSetter__", "isPrototypeOf", "propertyIsEnumerable",
		"toString", "valueOf", "__proto__", "toLocaleString":
		return true
	}
	return false
}

func unsupportedPopulateElement(element *ast.Node, pathText func(*ast.Node) (string, bool), depth int) bool {
	path, ok := pathText(tsx.Unreparse(element))
	if !ok {
		return true
	}
	segments := strings.Split(path, ".")
	return depth+len(segments) > maxRelationDepth || slices.ContainsFunc(segments, unsafeRelationKey)
}

// Reject unsupported paths before the shared tree builder runs.
func unsupportedPopulatePath(populate *ast.Node, pathText func(*ast.Node) (string, bool), depth int) bool {
	value := includesOuter(populate)
	if value == nil {
		return false
	}
	if ast.IsArrayLiteralExpression(value) {
		for _, element := range value.Elements() {
			if unsupportedPopulateElement(element, pathText, depth) {
				return true
			}
		}
		return false
	}
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	for _, property := range value.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return true
		}
		name, _ := perfanalysis.PropertyName(property)
		if name != "" && (depth >= maxRelationDepth || unsafeRelationKey(name) || unsupportedPopulatePath(tsx.Unreparse(property.Initializer()), pathText, depth+1)) {
			return true
		}
	}
	return false
}

// --- MikroORM

// `() => Post` -> the Post class.
func arrowTarget(factory *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	value := includesOuter(factory)
	if value == nil || !ast.IsArrowFunction(value) {
		return nil
	}
	body := tsx.Unreparse(value.Body())
	if body == nil || ast.IsBlock(body) {
		return nil
	}
	return classSymbolOf(body, typeChecker)
}

// A relation declared with `@OneToMany(() => Post, ...)` or `@OneToMany({ entity: () => Post })`.
// Explicit or opaque options may give the relation a different load strategy.
func mikroOrmRelation(classSymbol *ast.Symbol, name string, context *rule.Context) *cartesianJoinedGraphsRelation {
	member := memberNamed(classSymbol, name, context.Checker)
	if member == nil {
		return nil
	}
	for _, decorator := range perfanalysis.DecoratorsOf(member) {
		expression := tsx.Unreparse(decorator.Expression())
		if !ast.IsCallExpression(expression) {
			continue
		}
		callee := tsx.Unreparse(expression.Expression())
		if !perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, ormresolverslibrary.MIKRO_ORM_PACKAGES) {
			continue
		}
		symbol := perfanalysis.ResolvedSymbol(callee, context.Checker)
		if symbol == nil {
			continue
		}
		var isCollection bool
		switch symbol.Name {
		case "OneToMany", "ManyToMany":
			isCollection = true
		case "ManyToOne", "OneToOne":
		default:
			continue
		}
		var targetSymbol *ast.Symbol
		for _, argument := range tsx.Arguments(expression) {
			value := includesOuter(argument)
			if ast.IsArrowFunction(value) || ast.IsFunctionExpression(value) || ast.IsStringLiteralLike(value) {
				continue
			}
			if !ast.IsObjectLiteralExpression(value) {
				return nil
			}
			options := &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}
			if strategy, unknown := coresyntaxast.EffectiveProperty(value, "strategy", options, 0); strategy != nil || unknown {
				return nil
			}
			entity, unknown := coresyntaxast.EffectiveProperty(value, "entity", options, 0)
			if entity != nil && !unknown && ast.IsPropertyAssignment(entity) && targetSymbol == nil {
				targetSymbol = arrowTarget(entity.Initializer(), context.Checker)
			}
		}
		if targetSymbol == nil {
			targetSymbol = arrowTarget(astkit.Argument(expression, 0), context.Checker)
		}
		return &cartesianJoinedGraphsRelation{isCollection: isCollection, targetSymbol: targetSymbol}
	}
	return nil
}

// A spread or a repeated key could override the strategy, so only one plain `strategy` counts.
func usesJoinedStrategy(options *ast.Node, context *rule.Context) bool {
	strategies := 0
	for _, property := range options.Properties() {
		if ast.IsSpreadAssignment(property) {
			return false
		}
		if name, _ := coresyntaxast.StaticPropertyName(property.Name(), nil); name == "strategy" {
			strategies++
		}
	}
	if strategies != 1 {
		return false
	}
	property, unknown := coresyntaxast.EffectiveProperty(options, "strategy", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown || !ast.IsPropertyAssignment(property) {
		return false
	}
	strategy := includesOuter(property.Initializer())
	if value, _ := stringLiteralValue(strategy); value == joinedStrategy {
		return true
	}
	return ast.IsPropertyAccessExpression(strategy) && strategy.Name().Text() == joinedMember &&
		perfanalysis.DeclaredInPackage(context.FS(), strategy, context.Checker, ormresolverslibrary.MIKRO_ORM_PACKAGES)
}

func effectivePropertyValue(object *ast.Node, name string) *ast.Node {
	literal := includesOuter(object)
	if literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return nil
	}
	property, unknown := coresyntaxast.EffectiveProperty(literal, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if property == nil || unknown {
		return nil
	}
	if ast.IsPropertyAssignment(property) {
		return includesOuter(property.Initializer())
	}
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	return nil
}

func isExportedDeclaration(declaration *ast.Node) bool {
	list := tsx.Parent(declaration)
	if !ast.IsVariableDeclarationList(list) {
		return false
	}
	statement := tsx.Parent(list)
	return statement != nil && ast.IsVariableStatement(statement) && ast.HasSyntacticModifier(statement, ast.ModifierFlagsExport)
}

func isSafeAliasUse(use *ast.Node, readSite *ast.Node) bool {
	if use == readSite {
		return true
	}
	outer := coresyntaxast.OuterParentheses(use)
	parent := tsx.Parent(outer)
	if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != outer {
		return false
	}
	accessOuter := coresyntaxast.OuterParentheses(parent)
	accessParent := tsx.Parent(accessOuter)
	return !ast.IsAssignmentTarget(accessOuter) &&
		!ast.IsDeleteExpression(accessParent) &&
		!ast.IsPropertyAccessExpression(accessParent) &&
		!ast.IsElementAccessExpression(accessParent) &&
		!(ast.IsCallExpression(accessParent) && tsx.Unreparse(accessParent.Expression()) == accessOuter)
}

func unchangedAliasInitializer(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	return checkedAliasInitializer(node, typeChecker, isSafeAliasUse)
}

func checkedAliasInitializer(node *ast.Node, typeChecker *checker.Checker, allowed func(use, readSite *ast.Node) bool) *ast.Node {
	const maxAliasHops = 3
	current := node
	for hop := 0; hop < maxAliasHops; hop++ {
		symbol := perfanalysis.ResolvedSymbol(current, typeChecker)
		if symbol == nil {
			return nil
		}
		declaration := symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
			return nil
		}
		if !coresyntaxast.HasBitFlag(tsx.Parent(declaration).Flags, ast.NodeFlagsConst) || isExportedDeclaration(declaration) {
			return nil
		}
		for _, use := range requestnode.BindingUses(declaration, typeChecker) {
			if !allowed(use, current) {
				return nil
			}
		}
		value := includesOuter(declaration.Initializer())
		if !ast.IsIdentifier(value) {
			return value
		}
		current = value
	}
	return nil
}

type joinedPackageTypeCheck = func(*ast.Node, []string, []string) bool

var joinedPackageTypes = rule.NewKey[joinedPackageTypeCheck]("ormcartesian2.joinedPackageTypes")

func checkMikroOrmPopulate(call model.MethodCall, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	index, known := mikroOrmOptionsIndex(access.Name().Text())
	if !known || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.MIKRO_ORM_PACKAGES) {
		return
	}
	isPackageType := joinedPackageTypes.InFile(context, func() joinedPackageTypeCheck {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	receiver := tsx.Unreparse(access.Expression())
	if isPackageType(receiver, []string{mikroOrmMongoDB}, nil) {
		return
	}
	var entityClass *ast.Symbol
	if firstArgument := astkit.Argument(call, 0); firstArgument != nil {
		entityClass = classSymbolOf(firstArgument, context.Checker)
	}
	if entityClass == nil {
		entityClass = repositoryEntity(receiver, context.Checker)
		index--
	}
	options := includesOuter(astkit.Argument(call, index))
	if options != nil && ast.IsIdentifier(options) {
		options = unchangedAliasInitializer(options, context.Checker)
	}
	if entityClass == nil || options == nil || !ast.IsObjectLiteralExpression(options) || !usesJoinedStrategy(options, context) {
		return
	}
	populate := effectivePropertyValue(options, "populate")
	if populate != nil && ast.IsIdentifier(populate) {
		if initializer := unchangedAliasInitializer(populate, context.Checker); initializer != nil {
			populate = initializer
		}
	}
	pathText := func(node *ast.Node) (string, bool) {
		value := includesOuter(node)
		if value != nil && ast.IsIdentifier(value) {
			if initializer := unchangedAliasInitializer(value, context.Checker); initializer != nil {
				value = initializer
			}
		}
		return stringLiteralValue(value)
	}
	if unsupportedPopulatePath(populate, pathText, 0) {
		return
	}
	tree := relationTree(populate, context.Checker, pathText)
	lookup := func(classSymbol *ast.Symbol, name string) *cartesianJoinedGraphsRelation {
		return mikroOrmRelation(classSymbol, name, context)
	}
	if _, multiplies := joinsSiblingCollections(entityClass, tree, lookup); !multiplies {
		return
	}
	context.Report(access.Name(), cartesianJoinedGraphsRuleID, mikroOrmMessage, "", nil)
}

// --- Objection

// `'[pets, children.[pets, movies]]'` -> { pets: {}, children: { pets: {}, movies: {} } }; nil
// for recursion (`^`) or text this small parser does not understand.
func parseRelationExpression(text string) *relationTreeNode {
	// Bound decoration matching before examining untrusted source text.
	if jskit.Length(text) > maxObjectionRelationTextLength {
		return nil
	}
	source := relationDecorations.Replace(text, func(*jsre.Match) string { return "" })
	input := jsre.NewInput(source)
	var tokens []string
	for lastIndex := 0; lastIndex < len(source); {
		match := relationToken.ExecInput(input, lastIndex)
		if match == nil || match.Index != lastIndex {
			return nil
		}
		tokens = append(tokens, match.Groups[1])
		lastIndex = match.End()
	}
	position := 0
	// Every token is nonempty, so "" stands for undefined at the end of the input.
	nextToken := func() string {
		position++
		if position > len(tokens) {
			return ""
		}
		return tokens[position-1]
	}
	var path func(*relationTreeNode, int) bool
	// A comma-separated list of paths, each `name`, `name.path` or `name.[list]`.
	list := func(into *relationTreeNode, closing string, depth int) bool {
		for {
			if !path(into, depth) {
				return false
			}
			token := nextToken()
			if token == closing {
				return true
			}
			if token != "," {
				return false
			}
		}
	}
	path = func(into *relationTreeNode, depth int) bool {
		if depth >= maxRelationDepth {
			return false
		}
		token := nextToken()
		if token == "[" {
			return list(into, "]", depth+1)
		}
		if token == "" || !relationName.Test(token) || unsafeRelationKey(token) {
			return false
		}
		subtree, exists := into.Get(token)
		if !exists {
			subtree = newRelationTree()
			into.Set(token, subtree)
		}
		if position >= len(tokens) || tokens[position] != "." {
			return true
		}
		position++
		return path(subtree, depth+1)
	}
	tree := newRelationTree()
	if list(tree, "", 0) && position == len(tokens)+1 {
		return tree
	}
	return nil
}

// `{ pets: true, children: { pets: true } }` -> the same tree.
func objectRelationTree(value *ast.Node, depth int) *relationTreeNode {
	if depth >= maxRelationDepth || !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	tree := newRelationTree()
	for _, property := range value.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return nil
		}
		name, _ := perfanalysis.PropertyName(property)
		if name == "" || unsafeRelationKey(name) {
			return nil
		}
		nested := includesOuter(property.Initializer())
		if nested.Kind == ast.KindTrueKeyword {
			tree.Set(name, newRelationTree())
		} else {
			subtree := objectRelationTree(nested, depth+1)
			if subtree == nil {
				return nil
			}
			tree.Set(name, subtree)
		}
	}
	return tree
}

// The value a block returns when its last statement is its only return; a getter that returns from
// a branch could return other mappings.
func soleReturnValue(block *ast.Node) *ast.Node {
	statements := tsx.Statements(block)
	if len(statements) == 0 {
		return nil
	}
	last := statements[len(statements)-1]
	if !ast.IsReturnStatement(last) || last.Expression() == nil {
		return nil
	}
	returns := 0
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsReturnStatement(node) {
			returns++
		}
		if !ast.IsFunctionLike(node) {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(block)
	if returns == 1 {
		return includesOuter(last.Expression())
	}
	return nil
}

// The object literal of `static relationMappings = {...}`, `= () => ({...})` or a static getter.
func relationMappings(declaration *ast.Node) *ast.Node {
	for _, member := range declaration.Members() {
		if !ast.CanHaveModifiers(member) || !ast.HasSyntacticModifier(member, ast.ModifierFlagsStatic) {
			continue
		}
		if name, _ := perfanalysis.PropertyName(member); name != "relationMappings" {
			continue
		}
		var value *ast.Node
		if ast.IsPropertyDeclaration(member) {
			value = includesOuter(member.Initializer())
		}
		if ast.IsGetAccessorDeclaration(member) {
			value = member.Body()
		}
		if value != nil && ast.IsArrowFunction(value) {
			value = tsx.Unreparse(value.Body())
		}
		if value != nil && ast.IsBlock(value) {
			value = soleReturnValue(value)
		}
		if value != nil && ast.IsExpression(value) {
			if literal := includesOuter(value); ast.IsObjectLiteralExpression(literal) {
				return literal
			}
		}
		return nil
	}
	return nil
}

// `pets: { relation: Model.HasManyRelation, modelClass: Animal }` in the model's own mappings.
func objectionRelation(classSymbol *ast.Symbol, name string, context *rule.Context) *cartesianJoinedGraphsRelation {
	if classSymbol == nil {
		return nil
	}
	for _, declaration := range classSymbol.Declarations {
		if !ast.IsClassLike(declaration) {
			continue
		}
		mapping := effectivePropertyValue(relationMappings(declaration), name)
		kind := effectivePropertyValue(mapping, "relation")
		if kind != nil && ast.IsPropertyAccessExpression(kind) {
			kind = kind.Name()
		}
		if kind == nil || !ast.IsIdentifier(kind) || !perfanalysis.DeclaredInPackage(context.FS(), kind, context.Checker, []string{objection}) {
			continue
		}
		var isCollection bool
		switch kind.Text() {
		case "HasManyRelation", "ManyToManyRelation", "BelongsToManyRelation":
			isCollection = true
		case "BelongsToOneRelation", "HasOneRelation", "HasOneThroughRelation":
		default:
			continue
		}
		var targetSymbol *ast.Symbol
		if modelClass := effectivePropertyValue(mapping, "modelClass"); modelClass != nil {
			targetSymbol = classSymbolOf(modelClass, context.Checker)
			if targetSymbol == nil {
				targetSymbol = arrowTarget(modelClass, context.Checker)
			}
		}
		return &cartesianJoinedGraphsRelation{isCollection: isCollection, targetSymbol: targetSymbol}
	}
	return nil
}

// The model of `Person.query()` at the start of a builder chain.
func queryRootModel(receiver *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	current := includesOuter(receiver)
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(tsx.Unreparse(current.Expression())) {
		access := tsx.Unreparse(current.Expression())
		if access.Name().Text() == "query" && len(tsx.Arguments(current)) <= 1 {
			return classSymbolOf(tsx.Unreparse(access.Expression()), typeChecker)
		}
		current = includesOuter(access.Expression())
	}
	return nil
}

func clearsGraphAfter(call *ast.Node, context *rule.Context) bool {
	for current := call; ; {
		outer := coresyntaxast.OuterParentheses(current)
		parent := tsx.Parent(outer)
		if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != outer {
			return false
		}
		accessOuter := coresyntaxast.OuterParentheses(parent)
		next := tsx.Parent(accessOuter)
		if !ast.IsCallExpression(next) || tsx.Unreparse(next.Expression()) != accessOuter {
			return false
		}
		if parent.Name().Text() == "clearWithGraph" && perfanalysis.DeclaredInPackage(context.FS(), parent, context.Checker, []string{objection}) {
			return true
		}
		current = next
	}
}

func checkObjectionGraph(call model.MethodCall, context *rule.Context) {
	expression := includesOuter(astkit.Argument(call, 0))
	access := tsx.Unreparse(call.Expression())
	if expression == nil || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{objection}) {
		return
	}
	if clearsGraphAfter(call, context) {
		return
	}
	value := expression
	if ast.IsIdentifier(expression) {
		if initializer := perfanalysis.InitializerOf(expression, context.Checker); initializer != nil {
			value = initializer
		}
	}
	var tree *relationTreeNode
	if text, ok := stringLiteralValue(value); ok {
		tree = parseRelationExpression(text)
	} else if ast.IsObjectLiteralExpression(value) {
		// Even a property read can expose a nested graph to mutation.
		onlyUse := func(use, readSite *ast.Node) bool { return use == readSite }
		if value != expression && checkedAliasInitializer(expression, context.Checker, onlyUse) != value {
			return
		}
		tree = objectRelationTree(value, 0)
	}
	if tree == nil {
		return
	}
	rootModel := queryRootModel(tsx.Unreparse(access.Expression()), context.Checker)
	if rootModel == nil {
		return
	}
	lookup := func(classSymbol *ast.Symbol, name string) *cartesianJoinedGraphsRelation {
		return objectionRelation(classSymbol, name, context)
	}
	if _, multiplies := joinsSiblingCollections(rootModel, tree, lookup); !multiplies {
		return
	}
	context.Report(access.Name(), cartesianJoinedGraphsRuleID, objectionMessage, "", nil)
}

func CartesianJoinedGraphsCheck(context *rule.Context, call *ast.Node) {
	if !isMethodCall(call) {
		return
	}
	method := tsx.Unreparse(call.Expression()).Name().Text()
	if method == "withGraphJoined" {
		checkObjectionGraph(call, context)
		return
	}
	if _, ok := mikroOrmOptionsIndex(method); ok {
		checkMikroOrmPopulate(call, context)
	}
}

func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookCall,
		Name:  "orm/cartesian-joined-graphs#check",
		Unit:  "R-perf-orm-cartesian-2",
		Rules: []string{cartesianJoinedGraphsRuleID},
		Node:  CartesianJoinedGraphsCheck,
	})
}
