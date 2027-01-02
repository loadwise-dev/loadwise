package source

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Repeated find() calls by one key become a Map lookup.

type keyShape struct {
	parameterName  string
	property, key  *ast.Node
	typedParameter bool
}

// findLookupFacts is the finding's findLookup object.
type findLookupFacts struct {
	keyType                     string
	inferKey, numericKey, eager bool
}

func skipParenthesesOnly(node *ast.Node) *ast.Node {
	node = tsx.Unreparse(node)
	for node.Kind == ast.KindParenthesizedExpression {
		node = tsx.Unreparse(node.Expression())
	}
	return node
}

func hasAsyncModifier(node *ast.Node) bool {
	modifiers := node.Modifiers()
	if modifiers == nil {
		return false
	}
	for _, modifier := range modifiers.Nodes {
		if modifier.Kind == ast.KindAsyncKeyword && !tsx.IsReparsed(modifier) {
			return true
		}
	}
	return false
}

func lookupKeyShape(source *ast.SourceFile, call *ast.Node) *keyShape {
	arguments := call.Arguments()
	if len(arguments) != 1 || ast.IsOptionalChain(call) {
		return nil
	}
	callback := skipParenthesesOnly(arguments[0])
	if callback.Kind != ast.KindArrowFunction && callback.Kind != ast.KindFunctionExpression {
		return nil
	}
	if callback.Kind == ast.KindFunctionExpression && callback.AsFunctionExpression().AsteriskToken != nil ||
		hasAsyncModifier(callback) {
		return nil
	}
	parameters := tsx.Parameters(callback)
	if len(parameters) != 1 {
		return nil
	}
	parameter := parameters[0]
	declaration := parameter.AsParameterDeclaration()
	if parameter.Name().Kind != ast.KindIdentifier || declaration.Initializer != nil || declaration.DotDotDotToken != nil {
		return nil
	}
	body := callback.Body()
	if ast.IsBlock(body) {
		statements := tsx.Statements(body)
		if len(statements) != 1 || statements[0].Kind != ast.KindReturnStatement {
			return nil
		}
		body = statements[0].Expression()
		if body == nil {
			return nil
		}
	}
	comparison := skipParenthesesOnly(body)
	if comparison.Kind != ast.KindBinaryExpression ||
		comparison.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return nil
	}
	parameterName := parameter.Name().Text()
	sides := []*ast.Node{
		skipParenthesesOnly(comparison.AsBinaryExpression().Left),
		skipParenthesesOnly(comparison.AsBinaryExpression().Right),
	}
	var propertySides []*ast.Node
	for _, side := range sides {
		if propertyOfParameter(side, parameterName) {
			propertySides = append(propertySides, side)
		}
	}
	if len(propertySides) != 1 {
		return nil
	}
	property := propertySides[0]
	var key *ast.Node
	for _, side := range sides {
		if side != property {
			key = side
			break
		}
	}
	if key == nil || !pureKey(key) || mentionsName(key, parameterName) {
		return nil
	}
	return &keyShape{parameterName: parameterName, property: property, key: key,
		typedParameter: tsx.DeclaredType(parameter) != nil}
}

func propertyOfParameter(node *ast.Node, parameterName string) bool {
	if node.Kind != ast.KindPropertyAccessExpression || node.QuestionDotToken() != nil {
		return false
	}
	root := node.Expression()
	if root.Kind == ast.KindIdentifier {
		return root.Text() == parameterName
	}
	return propertyOfParameter(root, parameterName)
}

func pureKey(node *ast.Node) bool {
	value := skipParenthesesOnly(node)
	switch value.Kind {
	case ast.KindIdentifier, ast.KindThisKeyword, ast.KindStringLiteral, ast.KindNoSubstitutionTemplateLiteral,
		ast.KindNumericLiteral:
		return true
	case ast.KindPropertyAccessExpression, ast.KindNonNullExpression:
		return pureKey(value.Expression())
	case ast.KindElementAccessExpression:
		return pureKey(value.Expression()) && pureKey(value.AsElementAccessExpression().ArgumentExpression)
	}
	return false
}

// keyPathOf is the key path after the callback parameter, such as `.id` for `(item) => item.id === key`.
func keyPathOf(source *ast.SourceFile, shape *keyShape) string {
	path := tsx.SliceFrom(nodeText(source, shape.property), jskit.Length(shape.parameterName))
	return strings.Map(func(character rune) rune {
		if jskit.IsWhitespace(character) {
			return -1
		}
		return character
	}, path)
}

func receiverFind(source *ast.SourceFile, node *ast.Node, receiverText string) *keyShape {
	if node.Kind != ast.KindCallExpression || node.Expression().Kind != ast.KindPropertyAccessExpression {
		return nil
	}
	access := node.Expression()
	receiver := access.Expression()
	if access.Name().Text() != "find" || receiver.Kind != ast.KindIdentifier || receiver.Text() != receiverText {
		return nil
	}
	return lookupKeyShape(source, node)
}

// findKeyName names the Map after the last key property, unless another find() on the array uses a different path
// ending in that property.
func findKeyName(source *ast.SourceFile, receiverText string, shape *keyShape) string {
	path := keyPathOf(source, shape)
	last := propertyName(shape.property)
	clash := false
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if clash {
			return
		}
		if other := receiverFind(source, current, receiverText); other != nil && propertyName(other.property) == last &&
			keyPathOf(source, other) != path {
			clash = true
		} else {
			tsx.ForEachChild(current, visit)
		}
	}
	visit(source.AsNode())
	if !clash {
		return capitalize(last)
	}
	parts := strings.Split(path, ".")[1:]
	for index, part := range parts {
		parts[index] = capitalize(part)
	}
	return strings.Join(parts, "")
}

type blockFind struct {
	call      *ast.Node
	shape     *keyShape
	statement *ast.Node
}

func sameBlockFinds(source *ast.SourceFile, block *ast.Node, receiverText string, path string) []blockFind {
	var found []blockFind
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if shape := receiverFind(source, current, receiverText); shape != nil && keyPathOf(source, shape) == path {
			if where := outermostPlacement(source, current, receiverText, receiverText); where != nil {
				if statement := where.region; ast.IsStatement(statement) && tsx.Parent(statement) == block {
					found = append(found, blockFind{call: current, shape: shape, statement: statement})
				}
			}
		}
		tsx.ForEachChild(current, visit)
	}
	visit(block)
	return found
}

func assignsLookupKey(access *ast.Node, keys []string) bool {
	callee := outerParenthesized(access)
	call := tsx.Parent(callee)
	if !ast.IsCallExpression(call) || call.Expression() != callee {
		// An alias of Object.assign can be invoked later with an unknown patch.
		owner := skipOuter(access.Expression())
		return ast.IsIdentifier(owner) && owner.Text() == "Object"
	}
	arguments := call.Arguments()
	if len(arguments) == 0 || ast.IsObjectLiteralExpression(skipOuter(arguments[0])) {
		return false
	}
	if ast.IsSpreadElement(arguments[0]) {
		return true
	}
	for _, patch := range arguments[1:] {
		value := skipOuter(patch)
		if !ast.IsObjectLiteralExpression(value) || mayHaveProperty(value, keys...) {
			return true
		}
	}
	return false
}

// A match can escape through a local alias or closure. Without binding information,
// a write to any part of the indexed path can invalidate the cached lookup.
func writesLookupKey(regions []*ast.Node, property *ast.Node) bool {
	var keys []string
	for part := property; ast.IsPropertyAccessExpression(part); part = part.Expression() {
		keys = append(keys, propertyName(part))
	}
	var visit func(*ast.Node) bool
	visit = func(node *ast.Node) bool {
		if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
			name, known := coresyntaxast.StaticMemberName(node)
			if ast.IsAssignmentTarget(node) || ast.IsDeleteExpression(tsx.Parent(outerParenthesized(node))) {
				return !known || slices.Contains(keys, name)
			}
			if name == "assign" && assignsLookupKey(node, keys) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, visit)
	}
	return slices.ContainsFunc(regions, visit)
}

// mapConstruction is the `new Map(...)` indexing the array by the first lookup's key.
func mapConstruction(source *ast.SourceFile, receiverText string, shape *keyShape, facts findLookupFacts) lookupConstruction {
	typed := lookupTypeScriptFile.MatchString(source.FileName())
	pair := "[" + nodeText(source, shape.property) + ", " + shape.parameterName + "]"
	entry := "/** @type {const} */ (" + pair + ")"
	if typed {
		entry = pair + " as const"
	}
	calls := []string{".map((" + shape.parameterName + ") => " + entry + ")"}
	if facts.numericKey {
		calls = append(calls, ".filter(([key]) => !Number.isNaN(key))")
	}
	calls = append(calls, ".reverse()")
	// `new Map(entries)` infers the stored key type, which must accept every probe passed to get().
	if facts.inferKey && !shape.typedParameter {
		return lookupConstruction{open: "new Map(", array: receiverText, calls: calls, close: ")"}
	}
	mapType := "Map<" + facts.keyType + ", (typeof " + receiverText + ")[number]>"
	if typed {
		return lookupConstruction{open: "new " + mapType + "(", array: receiverText, calls: calls, close: ")"}
	}
	return lookupConstruction{open: "/** @type {" + mapType + "} */ (new Map(", array: receiverText, calls: calls,
		close: "))"}
}

// jsString is String(value) for the JSON values a finding holds.
func jsString(value jsv.Value) string {
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		return jskit.NumberToString(typed)
	case bool:
		if typed {
			return "true"
		}
		return "false"
	case nil:
		return "null"
	case []any:
		parts := make([]string, len(typed))
		for index, item := range typed {
			if item != nil && !jsv.IsUndefined(item) {
				parts[index] = jsString(item)
			}
		}
		return strings.Join(parts, ",")
	case *jsv.Object:
		return "[object Object]"
	}
	return "undefined"
}

func findLookupOf(finding *jsv.Object) (findLookupFacts, bool) {
	object, ok := finding.Get("findLookup").(*jsv.Object)
	if !ok || !object.Has("keyType") || !object.Has("inferKey") || !object.Has("numericKey") || !object.Has("eager") {
		return findLookupFacts{}, false
	}
	return findLookupFacts{
		keyType:    jsString(object.Get("keyType")),
		inferKey:   jsv.Truthy(object.Get("inferKey")),
		numericKey: jsv.Truthy(object.Get("numericKey")),
		eager:      jsv.Truthy(object.Get("eager")),
	}, true
}

func findFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	facts, ok := findLookupOf(input.Finding)
	if jsv.Truthy(input.Finding.Get("narrowsFindResult")) || !ok {
		return nil
	}
	call := calleeCall(input.Node)
	if call == nil || call.Expression().Kind != ast.KindPropertyAccessExpression || propertyName(call.Expression()) != "find" {
		return nil
	}
	receiver := call.Expression().Expression()
	if receiver.Kind != ast.KindIdentifier {
		return nil
	}
	shape := lookupKeyShape(source, call)
	if shape == nil || declaresNameWithin(source.AsNode(), "Number") || declaresNameWithin(source.AsNode(), "Map") {
		return nil
	}
	name := receiver.Text()
	taken := identifiersIn(source)
	mapName, ok := freshName(taken, name+"By"+findKeyName(source, name, shape))
	if !ok {
		return nil
	}
	where := outermostPlacement(source, call, name, name)
	if where == nil {
		return nil
	}
	type lookup struct {
		call  *ast.Node
		shape *keyShape
	}
	lookups := []lookup{{call: call, shape: shape}}
	covered := []*ast.Node{where.region}
	block := tsx.Parent(where.region)
	if ast.IsStatement(where.region) && block != nil && (ast.IsBlock(block) || block.Kind == ast.KindSourceFile) {
		group := sameBlockFinds(source, block, name, keyPathOf(source, shape))
		if len(group) > 1 {
			statements := tsx.Statements(block)
			first := slices.Index(statements, group[0].statement)
			last := slices.Index(statements, group[len(group)-1].statement)
			covered = jsSlice(statements, first, last+1)
			if !allOnlyReadMembers(source, covered, name, name) {
				return nil
			}
			where = statementPlacement(source, group[0].statement, name)
			if where == nil {
				return nil
			}
			lookups = lookups[:0]
			for _, entry := range group {
				lookups = append(lookups, lookup{call: entry.call, shape: entry.shape})
			}
		}
	}
	if writesLookupKey(covered, shape.property) {
		return nil
	}
	// Building early reads every key, so it needs facts.eager and an array the iteration leaves unchanged.
	eager := facts.eager
	if eager {
		for _, region := range covered {
			if !onlyReadOnlyMembers(source, region, name, name) {
				eager = false
				break
			}
		}
	}
	construction := mapConstruction(source, name, lookups[0].shape, facts)
	declarations, access, ok := lookupDeclarations(source, taken, declaredLookup{mapName, where, construction, eager})
	if !ok {
		return nil
	}
	edits := where.edits(declarations...)
	for _, each := range lookups {
		edits = append(edits, sitefix.Edit{Start: nodeStart(source, each.call), End: each.call.End(),
			NewText: access + ".get(" + nodeText(source, each.shape.key) + ")"})
	}
	matching := "The first duplicate wins"
	if facts.numericKey {
		matching = "NaN keys are skipped and the first duplicate wins"
	}
	note := "The Map is built on the first lookup. " + matching + ", as with a strict-equality find(). This assumes " +
		"stable, side-effect-free keys, an unchanged array and non-null elements."
	if eager {
		note = "The Map is built once before the iteration. " + matching + ", as with a strict-equality find(). This " +
			"assumes stable keys and that `" + name + "` stays unchanged while the iteration runs."
	}
	return &sitefix.Result{Edits: edits, Note: note}
}
