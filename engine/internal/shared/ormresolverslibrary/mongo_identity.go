// Port of lib/performance/orm/mongo-identity.ts.
package ormresolverslibrary

import (
	"math"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// The literal keys of a plain filter object, or undefined (ok false) when a spread or computed name hides them.
func filterKeys(filter *ast.Node) (keys []string, ok bool) {
	keys = []string{}
	for _, property := range filter.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil, false
		}
		if ast.IsComputedPropertyName(property.Name()) {
			return nil, false
		}
		keys = append(keys, property.Name().Text())
	}
	return keys, true
}

var hexObjectIdPattern = jsre.MustCompile(`^[0-9a-f]{24}$`, "i")

func literalIdentityKey(node *ast.Node, mongoose bool) (key string, ok bool) {
	inner := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsStringLiteral(inner) || ast.IsNoSubstitutionTemplateLiteral(inner) {
		if mongoose && hexObjectIdPattern.Test(inner.Text()) {
			return "oid:" + jskit.ToLowerCase(inner.Text()), true
		}
		return "s:" + inner.Text(), true
	}
	if ast.IsNumericLiteral(inner) {
		return "n:" + jskit.NumberToString(numberOf(inner.Text())), true
	}
	if ast.IsPrefixUnaryExpression(inner) &&
		inner.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
		ast.IsNumericLiteral(inner.AsPrefixUnaryExpression().Operand) {
		return "n:" + jskit.NumberToString(-numberOf(inner.AsPrefixUnaryExpression().Operand.Text())), true
	}
	if ast.IsBigIntLiteral(inner) {
		return "b:" + inner.Text(), true
	}
	switch inner.Kind {
	case ast.KindTrueKeyword:
		return "true", true
	case ast.KindFalseKeyword:
		return "false", true
	case ast.KindNullKeyword:
		return "null", true
	}
	return "", false
}

// numberOf is Number(text); NaN when the text is not a number.
func numberOf(text string) float64 {
	value, ok := jskit.ToNumber(text)
	if !ok {
		return math.NaN()
	}
	return value
}

func isRegexExpression(node *ast.Node, checker *checker.Checker) bool {
	inner := ast.SkipOuterExpressions(node, ast.OEKAll)
	if ast.IsRegularExpressionLiteral(inner) {
		return true
	}
	if ast.IsNewExpression(inner) && ast.IsIdentifier(inner.Expression()) && inner.Expression().Text() == "RegExp" {
		return true
	}
	symbol := checker.GetTypeAtLocation(inner).Symbol()
	return symbol != nil && symbol.Name == "RegExp"
}

// A collection can inherit a default collation that the query does not name, and one such as
// `{locale: 'en', strength: 2}` makes `['a', 'A']` one identity. Folding case and diacritics keeps the
// distinctness claim to values that stay apart under any ordinary collation.
func foldedIdentity(key string) string {
	decomposed := jskit.Normalize(key, "NFD")
	var builder strings.Builder
	for _, character := range decomposed {
		// The combining diacritical marks `[\u0300-\u036f]`.
		if character >= 0x0300 && character <= 0x036f {
			continue
		}
		builder.WriteRune(character)
	}
	return jskit.ToLowerCase(builder.String())
}

// NamesIdentity is namesIdentity of mongo-identity.ts, for an ObjectLiteralExpression filter. True when the filter
// names the `_id`, so its identity predicate decides the row count.
func NamesIdentity(filter *ast.Node) bool {
	keys, ok := filterKeys(filter)
	return ok && containsKey(keys, "_id")
}

func containsKey(keys []string, wanted string) bool {
	for _, key := range keys {
		if key == wanted {
			return true
		}
	}
	return false
}

// lastNamedProperty is `properties.findLast((property) => property.name && !isComputedPropertyName(property.name) &&
// property.name.text === name)`.
func lastNamedProperty(properties []*ast.Node, name string) *ast.Node {
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		propertyName := property.Name()
		if propertyName != nil && !ast.IsComputedPropertyName(propertyName) && propertyName.Text() == name {
			return property
		}
	}
	return nil
}

func boolPointer(value bool) *bool {
	return &value
}

// SelectsMongoIdentity is selectsMongoIdentity of mongo-identity.ts, for an ObjectLiteralExpression filter. True when
// the filter fixes the `_id`, false when it visibly does not, nil (undefined) when the filter cannot be read. A
// membership test pins the identity only while it names one value.
func SelectsMongoIdentity(filter *ast.Node, checker *checker.Checker, mongoose bool) *bool {
	keys, ok := filterKeys(filter)
	if !ok {
		return nil
	}
	if !containsKey(keys, "_id") {
		return boolPointer(false)
	}
	identity := lastNamedProperty(filter.Properties(), "_id")
	if identity == nil || !ast.IsPropertyAssignment(identity) {
		return boolPointer(true)
	}
	value := ast.SkipOuterExpressions(identity.Initializer(), ast.OEKAll)
	if isRegexExpression(value, checker) {
		return boolPointer(false)
	}
	// A whole-value membership array is not one identity, even though the driver compares it as a value.
	if !ast.IsObjectLiteralExpression(value) {
		return boolPointer(!checker.IsArrayType(checker.GetTypeAtLocation(value)))
	}
	operators, ok := filterKeys(value)
	if !ok {
		return nil
	}
	if containsKey(operators, "$eq") || everyKey(operators, func(key string) bool { return !strings.HasPrefix(key, "$") }) {
		return boolPointer(true)
	}
	if !containsKey(operators, "$in") {
		return boolPointer(false)
	}
	hasExcludingSibling := false
	for _, key := range operators {
		if strings.HasPrefix(key, "$") && key != "$in" && key != "$exists" {
			hasExcludingSibling = true
			break
		}
	}
	membership := lastNamedProperty(value.Properties(), "$in")
	if membership == nil || !ast.IsPropertyAssignment(membership) {
		return nil
	}
	rawValues := ast.SkipOuterExpressions(membership.Initializer(), ast.OEKAll)
	initializer := rawValues
	if ast.IsIdentifier(rawValues) {
		initializer = nil
		if constant := collections.UnchangedConstant(rawValues, checker); constant != nil {
			initializer = constant.Binding.Initializer()
		}
	}
	var resolved *ast.Node
	if initializer != nil {
		resolved = ast.SkipOuterExpressions(initializer, ast.OEKAll)
	}
	if resolved == nil || !ast.IsArrayLiteralExpression(resolved) {
		return nil
	}
	elements := resolved.Elements()
	for _, element := range elements {
		if ast.IsSpreadElement(element) {
			return nil
		}
	}
	for _, element := range elements {
		if isRegexExpression(element, checker) {
			return boolPointer(false)
		}
	}
	if len(elements) <= 1 {
		return boolPointer(true)
	}
	definedKeys := []string{}
	for _, element := range elements {
		if key, defined := literalIdentityKey(element, mongoose); defined {
			definedKeys = append(definedKeys, key)
		}
	}
	// Values the collation may fold together do not prove more than one identity.
	foldedKeys := jskit.NewSet[string]()
	for _, key := range definedKeys {
		foldedKeys.Add(foldedIdentity(key))
	}
	if foldedKeys.Len() > 1 {
		if hasExcludingSibling {
			return nil
		}
		return boolPointer(false)
	}
	if len(definedKeys) < len(elements) {
		return nil
	}
	// Identical values name one identity whatever the collation; case or accent variants do not.
	if jskit.NewSet(definedKeys...).Len() == 1 {
		return boolPointer(true)
	}
	return nil
}

func everyKey(keys []string, test func(key string) bool) bool {
	for _, key := range keys {
		if !test(key) {
			return false
		}
	}
	return true
}
