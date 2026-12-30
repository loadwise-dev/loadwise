package ormcartesian2

// orm-cartesian-include: one SQL query that joins two or more collection relations returns one row
// per combination of their items (rows = size of one collection times size of the other), so the
// response is mostly duplicated data. Prisma is not checked: it runs a separate query per relation
// unless the `relationJoins` preview is combined with
// `relationLoadStrategy: 'join'`, which is not detected. Relations are read from the entity class
// declarations (property type or relation decorator) instead of the type checker, which keeps the
// rule identical on both compiler engines.
import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	cartesianIncludesRuleID = "orm-cartesian-include"
	minCollections          = 2
	typeormPackage          = "typeorm"
	fixHint                 = "Load the second collection in its own query"
)

func init() {
	rule.Register(rule.Entry{
		Hook:  perf.HookCall,
		Name:  "orm/cartesian-includes#check",
		Unit:  "R-perf-orm-cartesian-2",
		Rules: []string{cartesianIncludesRuleID},
		Node:  CartesianIncludesCheck,
	})
}

func typeormCountedJoin(method string) bool {
	return method == "leftJoinAndSelect" || method == "innerJoinAndSelect"
}

func sequelizeFindMethod(method string) (int, bool) {
	switch method {
	case "findAll", "findOne", "findAndCountAll":
		return 0, true
	case "findByPk":
		return 1, true
	}
	return 0, false
}

// A relation property of an entity class: whether it holds a list, and the class it points at.
type relation struct {
	isCollection bool
	targetSymbol *ast.Symbol
}

// The nested relation names of a `relations` option, by name.
type relationTreeNode struct {
	*jskit.Map[string, *relationTreeNode]
}

func newRelationTree() *relationTreeNode {
	return &relationTreeNode{jskit.NewMap[string, *relationTreeNode]()}
}

// One entry of a Sequelize `include` array.
type includeDescriptionValue struct {
	model       *ast.Node
	association string
	separate    bool
	nested      *ast.Node
}

func includesOuter(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

func isMethodCall(call *ast.Node) bool {
	return ast.IsPropertyAccessExpression(tsx.Unreparse(call.Expression()))
}

func typeormMessage() string {
	return "This query joins two collection relations in one SQL statement, so it returns one row per combination of their items and the result grows as the product of the two sizes. " + fixHint + " (set `relationLoadStrategy: 'query'` or run a separate query)."
}

func sequelizeMessage() string {
	return "This query includes two collection associations in one SQL statement, so it returns one row per combination of their items and the result grows as the product of the two sizes. " + fixHint + " (add `separate: true` to the include)."
}

func stringLiteralValue(node *ast.Node) (string, bool) {
	value := includesOuter(node)
	if value != nil && ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	return "", false
}

func classSymbolIn(symbol *ast.Symbol) *ast.Symbol {
	if symbol != nil && symbol.Flags&ast.SymbolFlagsClass != 0 {
		return symbol
	}
	return nil
}

// The class named by an expression such as `User`.
func classSymbolOf(expression *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	return classSymbolIn(perfanalysis.ResolvedSymbol(includesOuter(expression), typeChecker))
}

func classSymbolOfTypeNode(typeNode *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if typ := typeChecker.GetTypeAtLocation(typeNode); typ != nil {
		return classSymbolIn(typ.Symbol())
	}
	return nil
}

func isNullishType(typeNode *ast.Node) bool {
	return typeNode.Kind == ast.KindUndefinedKeyword ||
		(ast.IsLiteralTypeNode(typeNode) && typeNode.AsLiteralTypeNode().Literal.Kind == ast.KindNullKeyword)
}

// `Post | null` -> `Post`.
func withoutNullish(typeNode *ast.Node) *ast.Node {
	if !ast.IsUnionTypeNode(typeNode) {
		return typeNode
	}
	var remaining *ast.Node
	for _, member := range typeNode.AsUnionTypeNode().Types.Nodes {
		if isNullishType(member) {
			continue
		}
		if remaining != nil {
			return nil
		}
		remaining = member
	}
	return remaining
}

// `Post[]` or `Array<Post>` -> the element type node; undefined for anything else.
func listElementType(typeNode *ast.Node) *ast.Node {
	if ast.IsArrayTypeNode(typeNode) {
		return typeNode.AsArrayTypeNode().ElementType
	}
	if !ast.IsTypeReferenceNode(typeNode) {
		return nil
	}
	name := typeNode.AsTypeReferenceNode().TypeName
	if !ast.IsIdentifier(name) || (name.Text() != "Array" && name.Text() != "ReadonlyArray") {
		return nil
	}
	if arguments := typeNode.TypeArguments(); len(arguments) > 0 {
		return arguments[0]
	}
	return nil
}

// A relation decorator such as `@OneToMany(() => Post)`.
func collectionDecorator(member *ast.Node) *ast.Node {
	if member.Modifiers() == nil {
		return nil
	}
	for _, modifier := range member.Modifiers().Nodes {
		if !ast.IsDecorator(modifier) {
			continue
		}
		expression := tsx.Unreparse(modifier.Expression())
		if !ast.IsCallExpression(expression) {
			continue
		}
		callee := tsx.Unreparse(expression.Expression())
		if !ast.IsIdentifier(callee) {
			continue
		}
		switch callee.Text() {
		case "OneToMany", "ManyToMany", "HasMany", "BelongsToMany":
			return modifier
		}
	}
	return nil
}

// `@OneToMany(() => Post, ...)` -> the Post class.
func decoratorTarget(decorator *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	if decorator == nil {
		return nil
	}
	factory := includesOuter(astkit.Argument(tsx.Unreparse(decorator.Expression()), 0))
	if factory == nil || !ast.IsArrowFunction(factory) {
		return nil
	}
	body := tsx.Unreparse(factory.Body())
	if body == nil || ast.IsBlock(body) {
		return nil
	}
	return classSymbolOf(body, typeChecker)
}

func classProperties(classSymbol *ast.Symbol) []*ast.Node {
	if classSymbol == nil {
		return nil
	}
	var properties []*ast.Node
	for _, declaration := range classSymbol.Declarations {
		if !ast.IsClassLike(declaration) {
			continue
		}
		for _, member := range declaration.Members() {
			if ast.IsPropertyDeclaration(member) {
				properties = append(properties, member)
			}
		}
	}
	return properties
}

// A relation property of an entity class, or nil when the property is neither
// a list of entities nor a decorated collection relation.
func relationOf(member *ast.Node, typeChecker *checker.Checker) *relation {
	typeNode := tsx.DeclaredType(member)
	if typeNode != nil {
		typeNode = withoutNullish(typeNode)
	}
	var elementType *ast.Node
	if typeNode != nil {
		elementType = listElementType(typeNode)
	}
	decorator := collectionDecorator(member)
	targetNode := elementType
	if targetNode == nil {
		targetNode = typeNode
	}
	var targetSymbol *ast.Symbol
	if targetNode != nil {
		targetSymbol = classSymbolOfTypeNode(targetNode, typeChecker)
	}
	if targetSymbol == nil {
		targetSymbol = decoratorTarget(decorator, typeChecker)
	}
	if targetSymbol == nil && decorator == nil {
		return nil
	}
	return &relation{isCollection: elementType != nil || decorator != nil, targetSymbol: targetSymbol}
}

func relationTarget(classSymbol *ast.Symbol, name string, typeChecker *checker.Checker) *relation {
	for _, candidate := range classProperties(classSymbol) {
		if property, ok := perfanalysis.PropertyName(candidate); ok && property == name {
			return relationOf(candidate, typeChecker)
		}
	}
	return nil
}

// --- TypeORM query builder

// Calls of a builder chain from the first call to `call`.
func chainCalls(call *ast.Node) []*ast.Node {
	calls := []*ast.Node{call}
	receiver := includesOuter(call.Expression())
	for ast.IsPropertyAccessExpression(receiver) {
		inner := includesOuter(receiver.Expression())
		receiver = inner
		if ast.IsCallExpression(inner) {
			calls = append(calls, inner)
			receiver = includesOuter(inner.Expression())
		}
	}
	slices.Reverse(calls)
	return calls
}

// The entity class of `Repository<User>` typed declarations and `getRepository(User)` initializers.
func repositoryEntity(expression *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
	symbol := perfanalysis.ResolvedSymbol(includesOuter(expression), typeChecker)
	if symbol == nil {
		return nil
	}
	for _, declaration := range symbol.Declarations {
		if !ast.IsVariableDeclaration(declaration) && !ast.IsPropertyDeclaration(declaration) && !ast.IsParameterDeclaration(declaration) && !ast.IsPropertySignatureDeclaration(declaration) {
			continue
		}
		declaredType := tsx.DeclaredType(declaration)
		if declaredType != nil && ast.IsTypeReferenceNode(declaredType) && len(declaredType.TypeArguments()) > 0 {
			return classSymbolOfTypeNode(declaredType.TypeArguments()[0], typeChecker)
		}
		if ast.IsPropertySignatureDeclaration(declaration) {
			continue
		}
		initializer := includesOuter(declaration.Initializer())
		if initializer != nil && ast.IsCallExpression(initializer) && isMethodCall(initializer) && tsx.Unreparse(initializer.Expression()).Name().Text() == "getRepository" {
			if entity := astkit.Argument(initializer, 0); entity != nil {
				return classSymbolOf(entity, typeChecker)
			}
		}
	}
	return nil
}

func rootAlias(call *ast.Node, context *rule.Context) (string, *ast.Symbol) {
	arguments := tsx.Arguments(call)
	alias, _ := stringLiteralValue(astkit.Argument(call, len(arguments)-1))
	if alias == "" {
		return "", nil
	}
	for _, argument := range arguments {
		if _, ok := stringLiteralValue(argument); !ok {
			return alias, classSymbolOf(argument, context.Checker)
		}
	}
	return alias, repositoryEntity(tsx.Unreparse(call.Expression()).Expression(), context.Checker)
}

// The collection joins selected by a query builder chain, in order, with the aliases of every join resolved.
func selectedCollectionJoins(chain []*ast.Node, context *rule.Context) []*ast.Node {
	aliases := make(map[string]*ast.Symbol)
	var collections []*ast.Node
	for _, call := range chain {
		if !isMethodCall(call) {
			continue
		}
		method := tsx.Unreparse(call.Expression()).Name().Text()
		if method == "createQueryBuilder" || method == "from" {
			if alias, entityClass := rootAlias(call, context); entityClass != nil {
				aliases[alias] = entityClass
			}
			continue
		}
		isCounted := typeormCountedJoin(method)
		if !isCounted && method != "leftJoin" && method != "innerJoin" {
			continue
		}
		path, _ := stringLiteralValue(astkit.Argument(call, 0))
		segments := strings.Split(path, ".")
		joinAlias, _ := stringLiteralValue(astkit.Argument(call, 1))
		if len(segments) < 2 || segments[1] == "" {
			continue
		}
		target := relationTarget(aliases[segments[0]], segments[1], context.Checker)
		if target == nil {
			continue
		}
		if joinAlias != "" {
			aliases[joinAlias] = target.targetSymbol
		}
		if isCounted && target.isCollection {
			collections = append(collections, call)
		}
	}
	return collections
}

func checkQueryBuilderJoin(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{typeormPackage}) {
		return
	}
	collections := selectedCollectionJoins(chainCalls(call), context)
	if len(collections) != minCollections || collections[len(collections)-1] != call {
		return
	}
	context.Report(access.Name(), cartesianIncludesRuleID, typeormMessage(), "", nil)
}

// --- TypeORM find({ relations })

func addPath(tree *relationTreeNode, path string) {
	level := tree
	for segment := range strings.SplitSeq(path, ".") {
		subtree, ok := level.Get(segment)
		if !ok {
			subtree = newRelationTree()
			level.Set(segment, subtree)
		}
		level = subtree
	}
}

func relationTree(value *ast.Node, typeChecker *checker.Checker, pathText func(*ast.Node) (string, bool)) *relationTreeNode {
	tree := newRelationTree()
	node := includesOuter(value)
	if node == nil {
		return tree
	}
	if ast.IsArrayLiteralExpression(node) {
		for _, element := range node.Elements() {
			if path, _ := pathText(tsx.Unreparse(element)); path != "" {
				addPath(tree, path)
			}
		}
	} else if ast.IsObjectLiteralExpression(node) {
		for _, property := range node.Properties() {
			if !ast.IsPropertyAssignment(property) {
				continue
			}
			name, _ := perfanalysis.PropertyName(property)
			initializer := tsx.Unreparse(property.Initializer())
			if name != "" && !coresyntaxast.StaticFalsy(initializer, typeChecker) {
				tree.Set(name, relationTree(initializer, typeChecker, pathText))
			}
		}
	}
	return tree
}

func plainWhereField(where *ast.Node, name string) *ast.Node {
	if where == nil || !ast.IsObjectLiteralExpression(where) {
		return nil
	}
	// A computed sibling key (`[column]: true`) names another filter, not this relation; spreads and shorthand stay unproven.
	isProvableProperty := func(property *ast.Node) bool {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		_, ok := perfanalysis.PropertyName(property)
		return ok || ast.IsComputedPropertyName(property.Name())
	}
	matches := 0
	for _, property := range where.Properties() {
		if !isProvableProperty(property) {
			return nil
		}
		if key, ok := perfanalysis.PropertyName(property); ok && key == name {
			matches++
		}
	}
	if matches != 1 {
		return nil
	}
	return perfanalysis.ObjectProperty(where, name)
}

func hasUniqueColumnEquality(target *ast.Symbol, where *ast.Node, context *rule.Context) bool {
	if where == nil || !ast.IsObjectLiteralExpression(where) {
		return false
	}
	for _, member := range classProperties(target) {
		name, _ := perfanalysis.PropertyName(member)
		if name == "" {
			continue
		}
		equality := plainWhereField(where, name)
		if equality == nil || (!ast.IsStringLiteralLike(equality) && !ast.IsNumericLiteral(equality)) {
			continue
		}
		for _, decorator := range perfanalysis.DecoratorsOf(member) {
			expression := tsx.Unreparse(decorator.Expression())
			if !ast.IsCallExpression(expression) {
				continue
			}
			callee := tsx.Unreparse(expression.Expression())
			if !perfanalysis.DeclaredInPackage(context.FS(), callee, context.Checker, []string{typeormPackage}) {
				continue
			}
			if symbol := perfanalysis.ResolvedSymbol(callee, context.Checker); symbol == nil || symbol.Name != "Column" {
				continue
			}
			options := astkit.Argument(expression, 0)
			if options != nil && ast.IsStringLiteralLike(options) {
				options = astkit.Argument(expression, 1)
			}
			if unique := plainWhereField(options, "unique"); unique != nil && unique.Kind == ast.KindTrueKeyword {
				return true
			}
		}
	}
	return false
}

func collectionStats(entityClass *ast.Symbol, tree *relationTreeNode, context *rule.Context, where *ast.Node) (count int, hasSiblings bool) {
	branches := 0
	tree.Each(func(name string, subtree *relationTreeNode) {
		target := relationTarget(entityClass, name, context.Checker)
		if target == nil {
			return
		}
		relationWhere := plainWhereField(where, name)
		branchCount, nestedSiblings := collectionStats(target.targetSymbol, subtree, context, relationWhere)
		if target.isCollection && !hasUniqueColumnEquality(target.targetSymbol, relationWhere, context) {
			branchCount++
		}
		count += branchCount
		if branchCount != 0 {
			branches++
		}
		hasSiblings = hasSiblings || nestedSiblings || branches >= minCollections
	})
	return count, hasSiblings
}

func findEntityAndOptions(call *ast.Node, typeChecker *checker.Checker) (*ast.Symbol, *ast.Node) {
	entityClass := repositoryEntity(tsx.Unreparse(call.Expression()).Expression(), typeChecker)
	if entityClass != nil {
		return entityClass, astkit.Argument(call, 0)
	}
	if entity := astkit.Argument(call, 0); entity != nil {
		entityClass = classSymbolOf(entity, typeChecker)
	}
	return entityClass, astkit.Argument(call, 1)
}

func checkFindRelations(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{typeormPackage}) {
		return
	}
	entityClass, options := findEntityAndOptions(call, context.Checker)
	literal := includesOuter(options)
	if entityClass == nil || literal == nil || !ast.IsObjectLiteralExpression(literal) {
		return
	}
	if strategy, _ := stringLiteralValue(perfanalysis.ObjectProperty(literal, "relationLoadStrategy")); strategy == "query" {
		return
	}
	tree := relationTree(perfanalysis.ObjectProperty(literal, "relations"), context.Checker, stringLiteralValue)
	where := plainWhereField(literal, "where")
	count, hasSiblings := collectionStats(entityClass, tree, context, where)
	if count < minCollections {
		return
	}
	method := access.Name().Text()
	reason := ""
	if (method == "findOne" || method == "findOneOrFail") && !hasSiblings {
		reason = "Loads a single nested relation chain on one parent row rather than two sibling collections; verify the child lists stay small."
	}
	context.Report(access.Name(), cartesianIncludesRuleID, typeormMessage(), reason, nil)
}

// --- Sequelize include

func includeEntries(includeValue *ast.Node) []*ast.Node {
	value := includesOuter(includeValue)
	if value == nil {
		return nil
	}
	if ast.IsArrayLiteralExpression(value) {
		return value.Elements()
	}
	return []*ast.Node{value}
}

func isTrue(node *ast.Node) bool {
	return node != nil && includesOuter(node).Kind == ast.KindTrueKeyword
}

// `Author.hasMany(Post)` written in the same file as the query.
func hasAssociationCall(sourceFile *ast.SourceFile, parentClass, modelClass *ast.Symbol, typeChecker *checker.Checker) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsCallExpression(node) && isMethodCall(node) {
			access := tsx.Unreparse(node.Expression())
			method := access.Name().Text()
			isCollection := method == "hasMany" || method == "belongsToMany"
			isSameParent := perfanalysis.ResolvedSymbol(tsx.Unreparse(access.Expression()), typeChecker) == parentClass
			model := astkit.Argument(node, 0)
			isSameModel := model != nil && perfanalysis.ResolvedSymbol(model, typeChecker) == modelClass
			found = isCollection && isSameParent && isSameModel
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
	return found
}

// True when the parent model has the named property, or every property pointing at the model, typed as a list.
func isCollectionAssociation(parentExpression, modelExpression *ast.Node, associationName string, typeChecker *checker.Checker) bool {
	parentClass := classSymbolOf(parentExpression, typeChecker)
	if parentClass == nil {
		return false
	}
	if associationName != "" {
		target := relationTarget(parentClass, associationName, typeChecker)
		return target != nil && target.isCollection
	}
	if modelExpression == nil {
		return false
	}
	modelClass := classSymbolOf(modelExpression, typeChecker)
	if modelClass == nil {
		return false
	}
	var relations []*relation
	for _, member := range classProperties(parentClass) {
		if target := relationOf(member, typeChecker); target != nil && target.targetSymbol == modelClass {
			relations = append(relations, target)
		}
	}
	if len(relations) > 0 {
		for _, target := range relations {
			if !target.isCollection {
				return false
			}
		}
		return true
	}
	return hasAssociationCall(ast.GetSourceFileOfNode(parentExpression), parentClass, modelClass, typeChecker)
}

func includeDescription(entry *ast.Node) *includeDescriptionValue {
	value := includesOuter(entry)
	if ast.IsIdentifier(value) || ast.IsPropertyAccessExpression(value) {
		return &includeDescriptionValue{model: value}
	}
	if !ast.IsObjectLiteralExpression(value) {
		return nil
	}
	association := perfanalysis.ObjectProperty(value, "association")
	if association == nil {
		association = perfanalysis.ObjectProperty(value, "as")
	}
	alias, _ := stringLiteralValue(association)
	return &includeDescriptionValue{
		model:       perfanalysis.ObjectProperty(value, "model"),
		association: alias,
		separate:    isTrue(perfanalysis.ObjectProperty(value, "separate")),
		nested:      perfanalysis.ObjectProperty(value, "include"),
	}
}

func countIncludedCollections(parentExpression, includeValue *ast.Node, typeChecker *checker.Checker) int {
	count := 0
	for _, entry := range includeEntries(includeValue) {
		description := includeDescription(entry)
		if description == nil || description.separate {
			continue
		}
		if isCollectionAssociation(parentExpression, description.model, description.association, typeChecker) {
			count++
		}
		if description.model != nil {
			count += countIncludedCollections(description.model, description.nested, typeChecker)
		}
	}
	return count
}

// objectProperty reads the first literal assignment. Only rely on it when
// spreads, computed keys and duplicate fields cannot change that value.
func hasUnambiguousOptions(options *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(options) {
		return false
	}
	names := make(map[string]bool)
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		name, ok := perfanalysis.PropertyName(property)
		if !ok || names[name] {
			return false
		}
		names[name] = true
	}
	return true
}

func omitsJoinedAttributes(entry *ast.Node) bool {
	if !hasUnambiguousOptions(entry) {
		return false
	}
	attributes := perfanalysis.ObjectProperty(entry, "attributes")
	if attributes == nil || !ast.IsArrayLiteralExpression(attributes) || len(attributes.Elements()) != 0 {
		return false
	}
	for _, nested := range includeEntries(perfanalysis.ObjectProperty(entry, "include")) {
		if !omitsJoinedAttributes(tsx.Unreparse(nested)) {
			return false
		}
	}
	return true
}

var joinedAliasPattern = jsre.MustCompile(`^\$(\w+)\.\w+\$$`, "")

// A root where clause can depend on a joined alias even if no columns are
// returned for it. Loading that association separately would change the query.
func filterOnlyIncludes(include, where *ast.Node) bool {
	if where == nil || !ast.IsObjectLiteralExpression(where) {
		return false
	}
	aliases := make(map[string]bool)
	var collectAliases func(*ast.Node)
	collectAliases = func(value *ast.Node) {
		if ast.IsArrayLiteralExpression(value) {
			for _, element := range value.Elements() {
				collectAliases(tsx.Unreparse(element))
			}
			return
		}
		if !ast.IsObjectLiteralExpression(value) {
			return
		}
		for _, property := range value.Properties() {
			if !ast.IsPropertyAssignment(property) {
				continue
			}
			name, _ := perfanalysis.PropertyName(property)
			if match := joinedAliasPattern.Exec(name); match != nil {
				aliases[match.Groups[1]] = true
			}
			if ast.IsComputedPropertyName(property.Name()) {
				collectAliases(tsx.Unreparse(property.Initializer()))
			}
		}
	}
	collectAliases(where)
	if len(aliases) < minCollections {
		return false
	}
	for _, entry := range includeEntries(include) {
		description := includeDescription(entry)
		if description == nil || description.association == "" || !aliases[description.association] || !omitsJoinedAttributes(tsx.Unreparse(entry)) {
			return false
		}
	}
	return true
}

// Resolve later literal overrides. An opaque spread can still leave the
// visible aliases as filters, so check them before suggesting
// a separate query that would remove a required join.
func joinedOption(options *ast.Node, name string) (*ast.Node, bool) {
	property, unknown := coresyntaxast.EffectiveProperty(options, name, &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if unknown {
		return perfanalysis.ObjectProperty(options, name), true
	}
	if property == nil || !ast.IsPropertyAssignment(property) {
		return nil, false
	}
	return includesOuter(property.Initializer()), false
}

func checkSequelizeInclude(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	optionsIndex, ok := sequelizeFindMethod(access.Name().Text())
	if !ok {
		return
	}
	options := includesOuter(astkit.Argument(call, optionsIndex))
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.SEQUELIZE_PACKAGES) {
		return
	}
	include, includeUnknown := joinedOption(options, "include")
	if include == nil {
		return
	}
	if countIncludedCollections(tsx.Unreparse(access.Expression()), include, context.Checker) < minCollections {
		return
	}
	where, whereUnknown := joinedOption(options, "where")
	if filterOnlyIncludes(include, where) {
		reason := "The parent query filters by the joined aliases and selects no attributes from those associations."
		if includeUnknown || whereUnknown {
			reason = "The visible filters use the joined aliases. Check whether a spread or computed key overrides the filters or includes."
		}
		context.Report(access.Name(), cartesianIncludesRuleID,
			"These collection joins filter parent rows. If matches multiply, consider equivalent EXISTS predicates and preserve the original filters.",
			reason, nil)
		return
	}
	context.Report(access.Name(), cartesianIncludesRuleID, sequelizeMessage(), "", nil)
}

func CartesianIncludesCheck(context *rule.Context, call *ast.Node) {
	if !isMethodCall(call) {
		return
	}
	method := tsx.Unreparse(call.Expression()).Name().Text()
	if typeormCountedJoin(method) {
		checkQueryBuilderJoin(call, context)
		return
	}
	if _, ok := sequelizeFindMethod(method); ok {
		checkSequelizeInclude(call, context)
	}
	switch method {
	case "find", "findOne", "findOneOrFail", "findAndCount":
		checkFindRelations(call, context)
	}
}
