// Memory that grows with traffic or payload size: caches that never evict, and whole files or
// bodies held in memory only to be written out again.
package frontendfrontend2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/collectionsdatastores"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/collectionsjson"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const unitID = "R-perf-frontend-frontend-2"

const cacheRuleID = "unbounded-module-cache"

var cacheName = jsre.MustCompile(`(?:cache|memo|lookup)s?$`, "i")

// Name parts that mark a key as coming from a request, a tenant or a user, so its space grows with
// traffic.
var requestKeyParts = jskit.NewSet(
	"id", "ids", "uuid", "tenant", "user", "userid", "workspace", "workspaceid", "session", "email", "slug", "token",
	"req", "request", "args", "input", "params", "query", "body", "locale", "lang", "language",
)

const contextualKeyReason = "The key looks like it comes from configuration or code rather than from requests, so the key space may be small."

var startupFunction = jsre.MustCompile(`^(?:constructor|onModule[A-Za-z]+|onApplication[A-Za-z]+|register[A-Za-z]*|init[A-Za-z]*|bootstrap[A-Za-z]*|setup[A-Za-z]*)$`, "")
var listCacheName = jsre.MustCompile(`cache|memo|history`, "i")
var readMethods = jskit.NewSet("get", "has")

// Any use of these shows the collection is trimmed or reset, so it may be bounded elsewhere.
var evictionMembers = jskit.NewSet("delete", "clear", "shift", "pop", "splice")
var sizeMembers = jskit.NewSet("size", "length")

func isListInsertion(member string) bool {
	return member == "push" || member == "unshift"
}

func isGrowthMethod(member string) bool {
	return member == "set" || member == "add" || isListInsertion(member)
}

// isComparisonToken is `COMPARISON_TOKENS.has(kind)`.
func isComparisonToken(kind ast.Kind) bool {
	switch kind {
	case ast.KindLessThanToken, ast.KindLessThanEqualsToken, ast.KindGreaterThanToken, ast.KindGreaterThanEqualsToken,
		ast.KindEqualsEqualsToken, ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsToken,
		ast.KindExclamationEqualsEqualsToken:
		return true
	}
	return false
}

var scopeOptoutArguments = jsre.MustCompile(`REQUEST|TRANSIENT`, "")

// collectionShape is what an empty module-level or class-field initializer creates; "" is the TS undefined.
type collectionShape string

const (
	shapeObject collectionShape = "object"
	shapeArray  collectionShape = "array"
	shapeMap    collectionShape = "map"
	shapeSet    collectionShape = "set"
)

// writeUse is the node a write adds an entry through: `cache.set(key, v)` or `cache[key] = v`.
type writeUse struct {
	// node is the CallExpression or BinaryExpression.
	node   *ast.Node
	member string
	// receiver is the collection the write goes into.
	receiver *ast.Node
	// anchor is the part of the write a finding points at.
	anchor *ast.Node
	// key is nil where the TS has undefined.
	key *ast.Node
}

type useKind string

const (
	useWrite   useKind = "write"
	useRead    useKind = "read"
	useBounded useKind = "bounded"
	useOther   useKind = "other"
)

// collectionUse is how one reference to the collection is used; write is set for useWrite only.
type collectionUse struct {
	kind  useKind
	write *writeUse
}

type referencedUse struct {
	collectionUse
	reference *ast.Node
}

type keyVerdictKind string

const (
	verdictBounded keyVerdictKind = "bounded"
	verdictRequest keyVerdictKind = "request"
	verdictOther   keyVerdictKind = "other"
)

type cacheCandidate struct {
	name        string
	shape       collectionShape
	initializer *ast.Node
	references  []*ast.Node
}

// growthFinding is a collection that grows: the write that does it, and whether the key looks like configuration.
type growthFinding struct {
	write      *writeUse
	contextual bool
	shape      collectionShape
}

func isEmptyCollection(initializer *ast.Node) collectionShape {
	value := sharedmisc.UnwrapExpression(initializer)
	if value == nil {
		return ""
	}
	if ast.IsObjectLiteralExpression(value) {
		return shapeObject
	}
	if ast.IsArrayLiteralExpression(value) {
		return shapeArray
	}
	if ast.IsNewExpression(value) && ast.IsIdentifier(value.Expression()) && len(tsx.Arguments(value)) <= 1 {
		if value.Expression().Text() == "Map" {
			return shapeMap
		}
		if value.Expression().Text() == "Set" {
			return shapeSet
		}
	}
	return ""
}

func isSizeCapCheck(access *ast.Node) bool {
	current := access
	for tsx.Parent(current) != nil &&
		(ast.IsParenthesizedExpression(tsx.Parent(current)) ||
			(ast.IsBinaryExpression(tsx.Parent(current)) && !isComparisonToken(tsx.Parent(current).AsBinaryExpression().OperatorToken.Kind))) {
		current = tsx.Parent(current)
	}
	parent := tsx.Parent(current)
	if parent == nil {
		return false
	}
	if !ast.IsBinaryExpression(parent) || !isComparisonToken(parent.AsBinaryExpression().OperatorToken.Kind) {
		return false
	}
	binary := parent.AsBinaryExpression()
	other := binary.Right
	if tsx.Unreparse(binary.Left) != current {
		other = binary.Left
	}
	bound := ast.SkipOuterExpressions(other, ast.OEKAll)
	if !ast.IsNumericLiteral(bound) {
		return true
	}
	value, ok := jskit.ToNumber(bound.Text())
	return ok && value > 0
}

func isLiteralKey(key *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(key)
	return value == nil || ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value)
}

func isAssignmentTarget(access *ast.Node) bool {
	parent := tsx.Parent(access)
	if !ast.IsBinaryExpression(parent) {
		return false
	}
	binary := parent.AsBinaryExpression()
	return tsx.Unreparse(binary.Left) == access &&
		binary.OperatorToken.Kind >= ast.KindFirstAssignment &&
		binary.OperatorToken.Kind <= ast.KindLastAssignment
}

func cacheMember(access *ast.Node, shape collectionShape) (string, *ast.Node) {
	if ast.IsPropertyAccessExpression(access) {
		return access.Name().Text(), access.Name()
	}
	// A dictionary key such as "clear" is data, not a Map eviction method.
	if shape != shapeObject && ast.IsElementAccessExpression(access) {
		key := sharedmisc.UnwrapExpression(access.AsElementAccessExpression().ArgumentExpression)
		if key != nil && ast.IsStringLiteralLike(key) {
			return key.Text(), key
		}
	}
	return "", nil
}

// Classifies one reference to the collection as a read, a growing write, a bounding use, or an
// escape.
func classifyUse(reference *ast.Node, shape collectionShape) collectionUse {
	reference = sharedmisc.OutermostExpression(reference)
	parent := tsx.Parent(reference)
	if member, anchor := cacheMember(parent, shape); anchor != nil && tsx.Unreparse(parent.Expression()) == reference {
		if evictionMembers.Has(member) {
			return collectionUse{kind: useBounded}
		}
		if member == "length" && isAssignmentTarget(parent) {
			return collectionUse{kind: useBounded}
		}
		if sizeMembers.Has(member) {
			if isSizeCapCheck(parent) {
				return collectionUse{kind: useBounded}
			}
			return collectionUse{kind: useRead}
		}
		callee := sharedmisc.OutermostExpression(parent)
		call := tsx.Parent(callee)
		isCall := ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == callee
		if isCall && isGrowthMethod(member) {
			key := astkit.RawArgument(call, 0)
			// Reusing a literal key does not grow a Map or Set, but a list keeps every copy.
			if key == nil || !isListInsertion(member) && isLiteralKey(key) {
				return collectionUse{kind: useRead}
			}
			return collectionUse{kind: useWrite, write: &writeUse{
				node:     call,
				member:   member,
				receiver: tsx.Unreparse(parent.Expression()),
				anchor:   anchor,
				key:      key,
			}}
		}
		if readMethods.Has(member) {
			return collectionUse{kind: useRead}
		}
		return collectionUse{kind: useOther}
	}
	if ast.IsElementAccessExpression(parent) && tsx.Unreparse(parent.Expression()) == reference {
		if ast.IsDeleteExpression(tsx.Parent(parent)) {
			return collectionUse{kind: useBounded}
		}
		assignment := tsx.Parent(parent)
		if !isAssignmentTarget(parent) || !ast.IsBinaryExpression(assignment) {
			return collectionUse{kind: useRead}
		}
		argument := parent.AsElementAccessExpression().ArgumentExpression
		if isLiteralKey(argument) {
			return collectionUse{kind: useOther}
		}
		return collectionUse{kind: useWrite, write: &writeUse{
			node:     assignment,
			member:   "element",
			receiver: tsx.Unreparse(parent.Expression()),
			anchor:   parent,
			key:      argument,
		}}
	}
	if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().OperatorToken.Kind == ast.KindInKeyword {
		return collectionUse{kind: useRead}
	}
	return collectionUse{kind: useBounded}
}

func nearestFunction(node *ast.Node) *ast.Node {
	return tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
}

func startsWithin(root *ast.Node, node *ast.Node) bool {
	return node.Pos() >= root.Pos() && node.End() <= root.End()
}

// `const hit = cache.get(key); if (hit) return hit;` or `return cache.get(key)`: the function
// answers from the collection and fills it on a miss, which is what makes it a cache rather than a
// registry.
func mentionsAny(node *ast.Node, names *jskit.Set[string]) bool {
	mentioned := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if mentioned {
			return
		}
		if ast.IsIdentifier(child) && names.Has(child.Text()) {
			mentioned = true
		} else {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(node)
	return mentioned
}

func returnsCachedRead(functionNode *ast.Node, reads []*ast.Node) bool {
	body := functionNode.Body()
	if body == nil {
		return false
	}
	bound := jskit.NewSet[string]()
	returned := []*ast.Node{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) && node != functionNode {
			return
		}
		if ast.IsVariableDeclaration(node) && ast.IsIdentifier(node.Name()) && node.Initializer() != nil {
			initializer := node.Initializer()
			if slices.ContainsFunc(reads, func(read *ast.Node) bool { return startsWithin(initializer, read) }) {
				bound.Add(node.Name().Text())
			}
		}
		if ast.IsReturnStatement(node) && node.Expression() != nil {
			returned = append(returned, node.Expression())
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	return slices.ContainsFunc(returned, func(expression *ast.Node) bool {
		return slices.ContainsFunc(reads, func(read *ast.Node) bool { return startsWithin(expression, read) }) ||
			mentionsAny(expression, bound)
	})
}

func functionName(functionNode *ast.Node) string {
	if functionNode == nil {
		return ""
	}
	if ast.IsConstructorDeclaration(functionNode) {
		return "constructor"
	}
	name := functionNode.Name()
	if name != nil && ast.IsIdentifier(name) {
		return name.Text()
	}
	return ""
}

// Registries are filled while the application starts, not per request.
func isRuntimeWrite(node *ast.Node) bool {
	owner := nearestFunction(node)
	return owner != nil && !startupFunction.Test(functionName(owner))
}

func memoizes(write *writeUse, uses []referencedUse) bool {
	functionNode := nearestFunction(write.node)
	if functionNode == nil {
		return false
	}
	reads := []*ast.Node{}
	for _, use := range uses {
		if use.kind == useRead && nearestFunction(use.reference) == functionNode {
			reads = append(reads, use.reference)
		}
	}
	return len(reads) > 0 && returnsCachedRead(functionNode, reads)
}

func isBoundedType(typ *checker.Type) bool {
	if typ.IsUnion() {
		for _, member := range typ.Types() {
			if !isBoundedType(member) {
				return false
			}
		}
		return true
	}
	bounded := checker.TypeFlagsBooleanLike |
		checker.TypeFlagsEnumLike |
		checker.TypeFlagsStringLiteral |
		checker.TypeFlagsNumberLiteral |
		checker.TypeFlagsBigIntLiteral |
		checker.TypeFlagsNull |
		checker.TypeFlagsUndefined
	return coresyntaxast.HasBitFlag(typ.Flags(), bounded)
}

var camelBoundary = jsre.MustCompile(`([a-z0-9])([A-Z])`, "g")
var nonAlphanumeric = jsre.MustCompile(`[^a-z0-9]+`, "")

func nameParts(text string) []string {
	spaced := camelBoundary.Replace(text, func(match *jsre.Match) string { return match.Groups[1] + " " + match.Groups[2] })
	return nonAlphanumeric.Split(jskit.ToLowerCase(spaced))
}

// An identifier or member chain rooted in an import or a module-level binding, never in a parameter or local
// that a request could shape.
func isModuleLevelReference(expression *ast.Node, typeChecker *checker.Checker) bool {
	root := expression
	for ast.IsPropertyAccessExpression(root) {
		root = tsx.Unreparse(root.Expression())
	}
	if !ast.IsIdentifier(root) {
		return false
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(root); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration == nil || nearestFunction(declaration) == nil
}

// `list.includes(value) ? value : 'en'`: only a member of the list or the literal fallback gets past, so
// the list, not the caller, decides how many keys exist.
func isAllowlistSelection(value *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsConditionalExpression(value) || !ast.IsStringLiteralLike(value.AsConditionalExpression().WhenFalse) {
		return false
	}
	test := value.AsConditionalExpression().Condition
	if !ast.IsCallExpression(test) || !ast.IsPropertyAccessExpression(test.Expression()) {
		return false
	}
	arguments := tsx.Arguments(test)
	list := test.Expression().Expression()
	name := test.Expression().Name().Text()
	if !(name == "includes" || name == "has") || len(arguments) != 1 {
		return false
	}
	whenTrue := value.AsConditionalExpression().WhenTrue
	return ast.IsIdentifier(arguments[0]) &&
		ast.IsIdentifier(whenTrue) &&
		arguments[0].Text() == whenTrue.Text() &&
		isModuleLevelReference(list, typeChecker)
}

func isAllowlistedPart(part *ast.Node, keyStatement *ast.Node, typeChecker *checker.Checker) bool {
	if ast.IsStringLiteralLike(part) {
		return true
	}
	if !ast.IsIdentifier(part) {
		return false
	}
	initializer := sharedmisc.ConstInitializer(part, typeChecker)
	if initializer != nil {
		return isAllowlistSelection(initializer, typeChecker)
	}
	// A `let` value normalized by a statement in the key's own block before the key is built.
	symbol := typeChecker.GetSymbolAtLocation(part)
	block := tsx.Parent(keyStatement)
	if symbol == nil || !ast.IsBlock(block) {
		return false
	}
	target, _ := collections.WrittenBindings(block, typeChecker).Reassigned.Get(symbol)
	var assignment *ast.Node
	if target != nil {
		assignment = tsx.Parent(target)
	}
	if assignment == nil || !ast.IsBinaryExpression(assignment) {
		return false
	}
	binary := assignment.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindEqualsToken &&
		ast.IsExpressionStatement(tsx.Parent(assignment)) &&
		tsx.Parent(tsx.Parent(assignment)) == block &&
		assignment.End() <= keyStatement.Pos() &&
		isAllowlistSelection(binary.Right, typeChecker)
}

// A template with one finite substitution cannot have more values than that substitution.
// Multiple substitutions can multiply the key space even when each is individually small.
func templateKeyBounds(key *ast.Node, typeChecker *checker.Checker) (finite, allowlisted bool) {
	initializer := sharedmisc.UnwrapExpression(key)
	if ast.IsIdentifier(initializer) {
		initializer = sharedmisc.ConstInitializer(initializer, typeChecker)
	}
	if initializer == nil || !ast.IsTemplateExpression(initializer) {
		return false, false
	}
	spans := initializer.AsTemplateExpression().TemplateSpans.Nodes
	if len(spans) == 1 && isBoundedType(typeChecker.GetTypeAtLocation(spans[0].Expression())) {
		return true, false
	}
	statement := tsx.FindAncestor(initializer, ast.IsVariableStatement)
	if statement == nil || !ast.IsIdentifier(key) {
		return false, false
	}
	for _, span := range spans {
		if !isAllowlistedPart(span.Expression(), statement, typeChecker) {
			return false, false
		}
	}
	return false, true
}

var languageOrLocale = jsre.MustCompile(`^(?:language|locale)$`, "")

// `i18n.language || 'en'`: the site's own language setting, one value for the page, not request data. A
// getter (or a module that does not resolve) may differ per request, so only a plain property counts.
func isImportedLanguageSetting(value *ast.Node, typeChecker *checker.Checker) bool {
	setting := sharedmisc.UnwrapExpression(value)
	if setting == nil {
		setting = value
	}
	if ast.IsBinaryExpression(setting) && ast.IsStringLiteralLike(setting.AsBinaryExpression().Right) {
		left := setting.AsBinaryExpression().Left
		setting = sharedmisc.UnwrapExpression(left)
		if setting == nil {
			setting = left
		}
	}
	if !ast.IsPropertyAccessExpression(setting) || !languageOrLocale.Test(setting.Name().Text()) {
		return false
	}
	if coresyntaxast.ResolveImportedBinding(setting.Expression(), typeChecker, nil) == nil {
		return false
	}
	// The module must resolve to project source; an unresolved dependency inside it leaves the property untyped.
	imported := typeChecker.GetSymbolAtLocation(setting.Expression())
	target := imported
	if imported != nil && coresyntaxast.HasBitFlag(imported.Flags, ast.SymbolFlagsAlias) {
		target = typeChecker.GetAliasedSymbol(imported)
	}
	if target == nil || len(target.Declarations) == 0 {
		return false
	}
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(setting.Name()); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	return declaration == nil || !(ast.IsGetAccessorDeclaration(declaration) || ast.IsSetAccessorDeclaration(declaration))
}

func formatsWithIntl(parameter *ast.Node, body *ast.Node, typeChecker *checker.Checker) bool {
	for _, reference := range coresyntaxast.ReferencesOf(parameter, body, typeChecker) {
		argument := reference
		if ast.IsArrayLiteralExpression(tsx.Parent(reference)) {
			argument = tsx.Parent(reference)
		}
		constructor := tsx.Parent(argument)
		if !ast.IsNewExpression(constructor) {
			continue
		}
		if len(tsx.Arguments(constructor)) > 0 && tsx.Arguments(constructor)[0] == argument &&
			ast.IsPropertyAccessExpression(constructor.Expression()) &&
			coresyntaxast.IsUnshadowedGlobal(constructor.Expression().Expression(), "Intl", typeChecker) {
			return true
		}
	}
	return false
}

// A private helper that formats with `Intl` and whose key parameter every call fills from the imported
// language setting.
func isSiteLanguageParameter(key *ast.Node, typeChecker *checker.Checker) bool {
	var parameter *ast.Node
	if ast.IsIdentifier(key) {
		if symbol := typeChecker.GetSymbolAtLocation(key); symbol != nil {
			parameter = symbol.ValueDeclaration
		}
	}
	if parameter == nil || parameter.Kind != ast.KindParameter || !ast.IsIdentifier(parameter.Name()) {
		return false
	}
	functionNode := tsx.Parent(parameter)
	parameterSymbol := typeChecker.GetSymbolAtLocation(parameter.Name())
	if !ast.IsFunctionDeclaration(functionNode) ||
		functionNode.Name() == nil ||
		functionNode.Body() == nil ||
		!ast.IsSourceFile(tsx.Parent(functionNode)) ||
		parameter.AsParameterDeclaration().DotDotDotToken != nil ||
		parameter.Initializer() != nil ||
		hasExportModifier(functionNode) ||
		(parameterSymbol != nil && collections.WrittenBindings(functionNode.Body(), typeChecker).Reassigned.Has(parameterSymbol)) ||
		!formatsWithIntl(parameter.Name(), functionNode.Body(), typeChecker) {
		return false
	}
	position := slices.Index(tsx.Parameters(functionNode), parameter)
	callers := coresyntaxast.ReferencesOf(functionNode.Name(), tsx.Parent(functionNode), typeChecker)
	if len(callers) == 0 {
		return false
	}
	for _, reference := range callers {
		call := tsx.Parent(reference)
		var argument *ast.Node
		if ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == reference {
			argument = astkit.RawArgument(call, position)
		}
		if argument == nil || !isImportedLanguageSetting(argument, typeChecker) {
			return false
		}
	}
	return true
}

// hasExportModifier is `ts.getModifiers(node)?.some((modifier) => modifier.kind === ts.SyntaxKind.ExportKeyword)`.
func hasExportModifier(node *ast.Node) bool {
	modifiers := node.Modifiers()
	return modifiers != nil && slices.ContainsFunc(modifiers.Nodes, func(modifier *ast.Node) bool {
		return modifier.Kind == ast.KindExportKeyword
	})
}

func derivesFromRequest(key *ast.Node, typeChecker *checker.Checker) bool {
	unwrapped := sharedmisc.UnwrapExpression(key)
	if unwrapped == nil {
		unwrapped = key
	}
	if ast.IsCallExpression(unwrapped) {
		return false
	}
	var declaration *ast.Node
	if ast.IsIdentifier(key) {
		if symbol := typeChecker.GetSymbolAtLocation(key); symbol != nil {
			declaration = symbol.ValueDeclaration
		}
	}
	var declared *ast.Node
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		declared = declaration.Initializer()
	}
	// A call may map a request value onto a small set (`normalizeLocale(locale)`), so only the key's own
	// name counts as evidence; a firm finding needs the raw value in the key.
	var initializer *ast.Node
	if declared != nil {
		declaredValue := sharedmisc.UnwrapExpression(declared)
		if !ast.IsCallExpression(declaredValue) {
			initializer = declared
		}
	}
	text := nodeText(key)
	if initializer != nil {
		text += " " + nodeText(initializer)
	}
	return slices.ContainsFunc(nameParts(text), requestKeyParts.Has)
}

func collectionKeyIsBounded(write *writeUse, typeChecker *checker.Checker) bool {
	collectionType := typeChecker.GetTypeAtLocation(write.receiver)
	typeArguments := typeArgumentsOf(typeChecker, collectionType)
	return len(typeArguments) > 0 && isBoundedType(typeArguments[0])
}

// typeArgumentsOf is `checker.getTypeArguments(type)`, which is empty for a type that is no type reference.
func typeArgumentsOf(typeChecker *checker.Checker, typ *checker.Type) []*checker.Type {
	if typ.Flags()&checker.TypeFlagsObject == 0 || typ.ObjectFlags()&checker.ObjectFlagsReference == 0 {
		return nil
	}
	return typeChecker.GetTypeArguments(typ)
}

// 'bounded' when the key's type admits only a few values; otherwise 'request' or 'other' by where
// the key comes from.
func keyVerdict(write *writeUse, typeChecker *checker.Checker) keyVerdictKind {
	key := write.key
	if isListInsertion(write.member) {
		key = nil
	}
	if key == nil {
		return verdictRequest
	}
	if isBoundedType(typeChecker.GetTypeAtLocation(key)) || collectionKeyIsBounded(write, typeChecker) {
		return verdictBounded
	}
	finite, allowlisted := templateKeyBounds(key, typeChecker)
	if finite {
		return verdictBounded
	}
	bounded := allowlisted || collectionsjson.ConfiguredCacheKey(key, typeChecker) ||
		isSiteLanguageParameter(key, typeChecker)
	if derivesFromRequest(key, typeChecker) && !bounded {
		return verdictRequest
	}
	return verdictOther
}

// The first write that grows an unevicted collection, or nil when the collection looks
// bounded or is no cache.
func growingWrite(references []*ast.Node, shape collectionShape, name string, typeChecker *checker.Checker) *growthFinding {
	listOnly := shape == shapeArray
	if listOnly && !listCacheName.Test(name) {
		return nil
	}
	var uses []referencedUse
	if !listOnly {
		uses = make([]referencedUse, 0, len(references))
	}
	var writes []*writeUse
	for _, reference := range references {
		use := classifyUse(reference, shape)
		if use.kind == useBounded {
			return nil
		}
		if !listOnly {
			uses = append(uses, referencedUse{collectionUse: use, reference: reference})
		}
		if use.kind != useWrite || !isRuntimeWrite(use.write.node) {
			continue
		}
		if isListInsertion(use.write.member) != listOnly {
			return nil
		}
		writes = append(writes, use.write)
	}
	if len(writes) == 0 {
		return nil
	}
	isNamedCache := cacheName.Test(name) && slices.ContainsFunc(uses, func(use referencedUse) bool { return use.kind == useRead })
	if !listOnly && !isNamedCache && !slices.ContainsFunc(writes, func(write *writeUse) bool { return memoizes(write, uses) }) {
		return nil
	}
	// Prefer a request key to a contextual one, breaking ties by source position.
	var request, other *writeUse
	for _, write := range writes {
		if request != nil && request.node.Pos() <= write.node.Pos() {
			continue
		}
		switch keyVerdict(write, typeChecker) {
		case verdictRequest:
			request = write
		case verdictOther:
			if other == nil || write.node.Pos() < other.node.Pos() {
				other = write
			}
		}
	}
	if request != nil {
		return &growthFinding{write: request}
	}
	if other != nil {
		return &growthFinding{write: other, contextual: true}
	}
	return nil
}

func decoratorCalls(classNode *ast.Node) []*ast.Node {
	calls := []*ast.Node{}
	for _, decorator := range classNode.Decorators() {
		calls = append(calls, decorator.Expression())
	}
	return calls
}

const injectableDecorator = "Injectable"

// A singleton service lives for the process; request- and transient-scoped ones are rebuilt and
// drop their fields.
func isSingletonService(classNode *ast.Node) bool {
	var injectable *ast.Node
	for _, expression := range decoratorCalls(classNode) {
		target := expression
		if ast.IsCallExpression(expression) {
			target = expression.Expression()
		}
		if nodeText(target) == injectableDecorator {
			injectable = expression
			break
		}
	}
	return injectable != nil && !scopeOptoutArguments.Test(nodeText(injectable))
}

func isExported(statement *ast.Node) bool {
	return hasExportModifier(statement)
}

func reportGrowth(context *rule.Context, write *writeUse, label string, contextual bool) {
	target := write.receiver
	runtime := sharedmisc.ClassifyExecutionContextOf(context, ast.GetSourceFileOfNode(write.node), context.Program.TS).Runtime
	reason := ""
	switch {
	case runtime == sharedmisc.RuntimeTestFixture:
		reason = "Runs in a test or evaluation fixture rather than a long-lived server process."
	case runtime == sharedmisc.RuntimeCLITooling:
		reason = "Runs in CLI or developer tooling rather than a long-lived server process."
	case contextual:
		reason = contextualKeyReason
	case runtime == sharedmisc.RuntimeBrowser:
		reason = "Runs in a browser module whose cache lives for the current page/tab session rather than a shared server process."
	}
	context.Report(
		write.anchor,
		cacheRuleID,
		label+" `"+nodeText(target)+"` only grows: nothing in this file deletes, clears or size-checks it, so a long-lived process keeps every entry it was given until memory runs out. Bound it with an LRU or TTL (`lru-cache`, or evict when `size` passes a cap). Ignore if the key space is small and fixed.",
		reason,
		nil,
	)
}

func moduleCacheReferences(declaration *ast.Node, named []*ast.Node, shape collectionShape, typeChecker *checker.Checker) []*ast.Node {
	name := declaration.Name()
	// Only a write can make the collection grow, so a table nothing writes to skips the symbol queries.
	if !slices.ContainsFunc(named, func(reference *ast.Node) bool {
		return reference != name && classifyUse(reference, shape).kind == useWrite
	}) {
		return nil
	}
	var references []*ast.Node
	for _, reference := range named {
		if reference == name {
			continue
		}
		symbol := requestsql.ValueSymbol(reference, typeChecker)
		if symbol == nil {
			continue
		}
		target := symbol
		if coresyntaxast.HasBitFlag(symbol.Flags, ast.SymbolFlagsAlias) {
			target = typeChecker.GetAliasedSymbol(symbol)
		}
		if target != nil && target.ValueDeclaration == declaration {
			references = append(references, reference)
		}
	}
	return references
}

func moduleLevelCaches(sourceFile *ast.SourceFile, typeChecker *checker.Checker) []cacheCandidate {
	var caches []cacheCandidate
	var identifiers *jskit.Map[string, []*ast.Node]
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsVariableStatement(statement) || isExported(statement) {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			name := declaration.Name()
			if !ast.IsIdentifier(name) {
				continue
			}
			shape := isEmptyCollection(declaration.Initializer())
			if shape == "" {
				continue
			}
			// Most writes are to local collections. Only index the file if it owns a candidate.
			if identifiers == nil {
				identifiers = sharedmisc.IdentifiersByName(sourceFile.AsNode())
			}
			named, _ := identifiers.Get(name.Text())
			if references := moduleCacheReferences(declaration, named, shape, typeChecker); len(references) != 0 {
				caches = append(caches, cacheCandidate{
					name: name.Text(), shape: shape, initializer: declaration.Initializer(), references: references,
				})
			}
		}
	}
	return caches
}

func serviceFieldCaches(sourceFile *ast.SourceFile) []cacheCandidate {
	if !strings.Contains(sourceFile.Text(), injectableDecorator) {
		return nil
	}
	type fieldKey struct {
		owner  *ast.Node
		name   string
		static bool
	}
	var caches []cacheCandidate
	fields := make(map[fieldKey]int)
	tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
		if ast.IsClassDeclaration(node) && isSingletonService(node) {
			for _, member := range node.Members() {
				if !ast.IsPropertyDeclaration(member) || !ast.IsIdentifier(member.Name()) {
					continue
				}
				shape := isEmptyCollection(member.Initializer())
				if shape != "" {
					key := fieldKey{owner: node, name: member.Name().Text(), static: ast.IsStatic(member)}
					fields[key] = len(caches)
					caches = append(caches, cacheCandidate{name: key.name, shape: shape, initializer: member.Initializer()})
				}
			}
			return
		}
		if len(fields) == 0 || (!ast.IsPropertyAccessExpression(node) && !ast.IsElementAccessExpression(node)) ||
			sharedmisc.UnwrapExpression(node.Expression()).Kind != ast.KindThisKeyword {
			return
		}
		name, known := coresyntaxast.StaticMemberName(node)
		if !known {
			return
		}
		// Arrows inherit this. An inner class, object method or ordinary function owns its own this.
		member := ast.GetThisContainer(node, false, false)
		key := fieldKey{owner: tsx.Parent(member), name: name, static: ast.IsStatic(member)}
		if index, found := fields[key]; found {
			caches[index].references = append(caches[index].references, node)
		}
	})
	return caches
}

// Keyed by checker too in the TS: a watch refresh reuses the syntax tree of an unchanged file with a new checker.
// The per-file state of a program has the same lifetime.
var candidatesByFile = rule.NewKey[[]growthFinding]("frontendfrontend2.memory-growth.candidates")

// Resolve the constructor only for a reportable write. A local class named Map
// or Set may have a different retention policy.
func hasStandardCollection(candidate cacheCandidate, typeChecker *checker.Checker) bool {
	if candidate.shape != shapeMap && candidate.shape != shapeSet {
		return true
	}
	owner, _ := collections.StandardInterface(sharedmisc.UnwrapExpression(candidate.initializer), typeChecker)
	return candidate.shape == shapeMap && owner == "MapConstructor" ||
		candidate.shape == shapeSet && owner == "SetConstructor"
}

func candidatesOf(context *rule.Context) []growthFinding {
	return candidatesByFile.InFile(context, func() []growthFinding {
		found := []growthFinding{}
		candidates := append(moduleLevelCaches(context.File, context.Checker), serviceFieldCaches(context.File)...)
		for _, candidate := range candidates {
			growth := growingWrite(candidate.references, candidate.shape, candidate.name, context.Checker)
			if growth != nil && hasStandardCollection(candidate, context.Checker) {
				found = append(found, growthFinding{write: growth.write, contextual: growth.contextual, shape: candidate.shape})
			}
		}
		return found
	})
}

var shapeLabels = map[collectionShape]string{
	shapeMap:    "Map",
	shapeSet:    "Set",
	shapeObject: "Object cache",
	shapeArray:  "Array",
}

func checkCacheWrite(node *ast.Node, context *rule.Context) {
	for _, candidate := range candidatesOf(context) {
		if candidate.write.node == node {
			reportGrowth(context, candidate.write, shapeLabels[candidate.shape], candidate.contextual)
			return
		}
	}
}

// Check is check.
func Check(node *ast.Node, context *rule.Context) {
	access := sharedmisc.UnwrapExpression(node.Expression())
	if member, known := coresyntaxast.StaticMemberName(access); known && isGrowthMethod(member) {
		checkCacheWrite(node, context)
	}
	collectionsdatastores.CheckWholePayload(node, context)
}

// CheckAssignment is checkAssignment.
func CheckAssignment(node *ast.Node, context *rule.Context) {
	if ast.IsElementAccessExpression(tsx.Unreparse(node.AsBinaryExpression().Left)) {
		checkCacheWrite(node, context)
	}
}
