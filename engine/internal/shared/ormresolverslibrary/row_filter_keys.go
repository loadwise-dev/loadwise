// Port of lib/performance/orm/row-filter-keys.ts.
package ormresolverslibrary

import (
	"math"
	"math/big"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// ModelUniqueKeys is ModelUniqueKeys of row-filter-keys.ts.
type ModelUniqueKeys struct {
	UniqueSets       [][]string
	NonUniqueColumns *jskit.Set[string]
}

// Conventional key names used as a static heuristic.
var keyNames = jskit.NewSet("id", "_id")

// objectEqualityKeys returns nil when the TS returns undefined.
func objectEqualityKeys(filter *ast.Node, typeChecker *checker.Checker) *jskit.Set[string] {
	keys := jskit.NewSet[string]()
	for _, property := range filter.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		if ast.IsComputedPropertyName(property.Name()) {
			return nil
		}
		value := property.Name()
		if ast.IsPropertyAssignment(property) {
			value = property.Initializer()
		}
		kind := ClassifyPredicateValue(value, typeChecker)
		if kind == PredicateValueKindUnknown {
			return nil
		}
		if kind == PredicateValueKindSingle {
			keys.Add(property.Name().Text())
		}
	}
	return keys
}

func pinsAnyUniqueKey(pinnedKeys *jskit.Set[string], uniqueSets [][]string, nonUniqueColumns *jskit.Set[string], allowIdFallback bool) bool {
	for _, keySet := range uniqueSets {
		everyPinned := true
		for _, key := range keySet {
			if !pinnedKeys.Has(key) {
				everyPinned = false
				break
			}
		}
		if everyPinned {
			return true
		}
	}
	for _, key := range pinnedKeys.Values() {
		if (key == "_id" || (allowIdFallback && keyNames.Has(key))) && !nonUniqueColumns.Has(key) {
			return true
		}
	}
	return false
}

// opaqueAlternativesPinKey: alternatives is nil when the TS passes undefined.
func opaqueAlternativesPinKey(alternatives []*ast.Node, keysModel ModelUniqueKeys, typeChecker *checker.Checker, allowIdFallback bool) *bool {
	if alternatives == nil {
		return nil
	}
	if len(alternatives) != 1 {
		for _, alternative := range alternatives {
			if objectEqualityKeys(alternative, typeChecker) == nil {
				return nil
			}
		}
		return boolPointer(false)
	}
	keys := objectEqualityKeys(alternatives[0], typeChecker)
	if keys == nil {
		return nil
	}
	return boolPointer(pinsAnyUniqueKey(keys, keysModel.UniqueSets, keysModel.NonUniqueColumns, allowIdFallback))
}

// filterGroups splits the terms at every `or`; the groups hold the FilterCondition terms (every kind but `or`).
func filterGroups(terms []model.FilterTerm) [][]model.FilterTerm {
	groups := [][]model.FilterTerm{}
	group := []model.FilterTerm{}
	for _, term := range terms {
		if term.Kind != model.FilterTermKindOr {
			group = append(group, term)
		} else if len(group) > 0 {
			groups = append(groups, group)
			group = []model.FilterTerm{}
		}
	}
	if len(group) > 0 {
		groups = append(groups, group)
	}
	return groups
}

func groupPinsKey(group []model.FilterTerm, source model.RowSource, keysModel ModelUniqueKeys, typeChecker *checker.Checker) *bool {
	mongo := source.Library == model.RowLibraryMongoDB || source.Library == model.RowLibraryMongoose
	allowIdFallback := source.Library != model.RowLibraryMongoDB
	isMongoose := source.Library == model.RowLibraryMongoose
	columnEqualities := jskit.NewSet[string]()
	for _, term := range group {
		if term.Kind == model.FilterTermKindNullPredicate {
			continue
		}
		if term.Kind == model.FilterTermKindOpaque {
			pinned := opaqueAlternativesPinKey(term.ReadableAlternatives, keysModel, typeChecker, allowIdFallback)
			if pinned == nil || *pinned {
				return pinned
			}
			continue
		}
		if term.Kind == model.FilterTermKindObject {
			// `_id: {$in: [...]}` pins a row only while the predicate names one identity.
			if mongo && NamesIdentity(term.Node) {
				return SelectsMongoIdentity(term.Node, typeChecker, isMongoose)
			}
			keys := objectEqualityKeys(term.Node, typeChecker)
			if keys == nil {
				return nil
			}
			if pinsAnyUniqueKey(keys, keysModel.UniqueSets, keysModel.NonUniqueColumns, allowIdFallback) {
				return boolPointer(true)
			}
			continue
		}
		if term.Equality && term.Value != nil && ClassifyPredicateValue(term.Value, typeChecker) != PredicateValueKindMulti {
			columnEqualities.Add(term.Name)
		}
	}
	return boolPointer(pinsAnyUniqueKey(columnEqualities, keysModel.UniqueSets, keysModel.NonUniqueColumns, allowIdFallback))
}

// A compared key value as text: `1` and `1n` name the same key, BigInt literals keep their precision,
// and a fractional number does not pin a distinct integer key. ok is false when the TS returns undefined.
func integerKeyValue(expression *ast.Node) (text string, ok bool) {
	if expression == nil {
		return "", false
	}
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	var unary *ast.Node
	if ast.IsPrefixUnaryExpression(value) &&
		(value.AsPrefixUnaryExpression().Operator == ast.KindMinusToken || value.AsPrefixUnaryExpression().Operator == ast.KindPlusToken) {
		unary = value
	}
	negative := unary != nil && unary.AsPrefixUnaryExpression().Operator == ast.KindMinusToken
	operand := value
	if unary != nil {
		operand = ast.SkipOuterExpressions(unary.AsPrefixUnaryExpression().Operand, ast.OEKAll)
	}
	if ast.IsBigIntLiteral(operand) {
		literalText := operand.Text()
		digits, parsed := new(big.Int).SetString(strings.ReplaceAll(literalText[:len(literalText)-1], "_", ""), bigIntBase(literalText))
		if !parsed {
			// BigInt() throws a SyntaxError on text it cannot read.
			panic("SyntaxError: Cannot convert " + literalText + " to a BigInt")
		}
		if negative {
			digits.Neg(digits)
		}
		return digits.String(), true
	}
	literalSource := value
	if unary != nil {
		literalSource = operand
	}
	number, isNumber := literalEqualityValue(literalSource).(float64)
	if !isNumber || !isSafeInteger(number) {
		return "", false
	}
	if negative {
		number = -number
	}
	return jskit.NumberToString(number), true
}

// bigIntBase is the radix BigInt(string) reads: a `0x` prefix (the scanner keeps hex literals as written, and turns
// binary and octal ones into decimal) selects 16, anything else is decimal even with a leading zero.
func bigIntBase(literalText string) int {
	if strings.HasPrefix(literalText, "0x") || strings.HasPrefix(literalText, "0X") {
		return 0
	}
	return 10
}

// isSafeInteger is Number.isSafeInteger.
func isSafeInteger(number float64) bool {
	return !math.IsInf(number, 0) && !math.IsNaN(number) && math.Trunc(number) == number && math.Abs(number) <= 9007199254740991
}

type integerKeyEntry struct {
	name  string
	value string
}

func integerKeyEquality(term model.FilterTerm, typeChecker *checker.Checker) (entry integerKeyEntry, ok bool) {
	var name string
	hasName := false
	var expression *ast.Node
	if term.Kind == model.FilterTermKindColumn {
		if !term.Equality {
			return integerKeyEntry{}, false
		}
		name, hasName = term.Name, true
		expression = term.Value
	} else if term.Kind == model.FilterTermKindObject {
		keys := objectEqualityKeys(term.Node, typeChecker)
		var property *ast.Node
		if properties := term.Node.Properties(); len(properties) > 0 {
			property = properties[0]
		}
		if keys == nil || keys.Len() != 1 || property == nil || !ast.IsPropertyAssignment(property) {
			return integerKeyEntry{}, false
		}
		name, hasName = keys.Values()[0], true
		expression = property.Initializer()
	}
	if !hasName {
		return integerKeyEntry{}, false
	}
	value, hasValue := integerKeyValue(expression)
	if !hasValue {
		return integerKeyEntry{}, false
	}
	return integerKeyEntry{name: name, value: value}, true
}

// The key that simple readable branches compare against distinct integer values, if there is one (ok false: none).
func distinctIntegerKey(groups [][]model.FilterTerm, typeChecker *checker.Checker) (key string, ok bool) {
	// Other predicates may make a branch contradictory. Compare only a lone equality in each branch,
	// ignoring null tests unless a `whereNull` constrains the same or an unknown column.
	hasKey := false
	values := jskit.NewSet[string]()
	for _, group := range groups {
		nonNullTerms := []model.FilterTerm{}
		for _, term := range group {
			if term.Kind != model.FilterTermKindNullPredicate {
				nonNullTerms = append(nonNullTerms, term)
			}
		}
		if len(nonNullTerms) != 1 {
			return "", false
		}
		entry, found := integerKeyEquality(nonNullTerms[0], typeChecker)
		if !found {
			return "", false
		}
		if !hasKey {
			key, hasKey = entry.name, true
		} else if entry.name != key {
			return "", false
		}
		for _, term := range group {
			if term.Kind == model.FilterTermKindNullPredicate && (term.NotNull == nil || !*term.NotNull) &&
				(term.Column == nil || *term.Column == entry.name) {
				return "", false
			}
		}
		values.Add(entry.value)
	}
	if values.Len() > 1 {
		return key, true
	}
	return "", false
}

// PinsUniqueKey is pinsUniqueKey of row-filter-keys.ts. True when the filter fixes a key column (or full composite
// key), false when it visibly does not, and nil (undefined) when the filter cannot be read.
// A visible branch without a key restriction can return multiple rows. When all alternatives
// pin keys, a report requires distinct values on the same key in simple readable branches.
func PinsUniqueKey(source model.RowSource, keysModel ModelUniqueKeys, typeChecker *checker.Checker) *bool {
	groups := filterGroups(source.Filters)
	if len(groups) == 0 {
		return boolPointer(false)
	}
	if len(groups) == 1 {
		return groupPinsKey(groups[0], source, keysModel, typeChecker)
	}
	for _, group := range groups {
		if pinned := groupPinsKey(group, source, keysModel, typeChecker); pinned != nil && !*pinned {
			return boolPointer(false)
		}
	}
	// Distinct values on one key prove separate rows only while every branch is the whole filter, and
	// a `whereNull` predicate in a branch can narrow that branch when it names the same column.
	if !source.Joined {
		if _, distinct := distinctIntegerKey(groups, typeChecker); distinct {
			return boolPointer(false)
		}
	}
	return nil
}

// literalEqualityValue returns a string, a float64, a bool or nil (undefined).
func literalEqualityValue(expression *ast.Node) any {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsStringLiteralLike(value) {
		return value.Text()
	}
	if value.Kind == ast.KindTrueKeyword {
		return true
	}
	if value.Kind == ast.KindFalseKeyword {
		return false
	}
	negative := false
	numeric := value
	if ast.IsPrefixUnaryExpression(numeric) && numeric.AsPrefixUnaryExpression().Operator == ast.KindMinusToken {
		negative = true
		numeric = ast.SkipOuterExpressions(numeric.AsPrefixUnaryExpression().Operand, ast.OEKAll)
	}
	if ast.IsNumericLiteral(numeric) {
		parsed, ok := jskit.ToNumber(numeric.Text())
		if ok && !math.IsInf(parsed, 0) && !math.IsNaN(parsed) {
			if negative {
				return -parsed
			}
			return parsed
		}
	}
	return nil
}

func mongoEqualityValue(expression *ast.Node) any {
	direct := literalEqualityValue(expression)
	if direct != nil {
		return direct
	}
	unwrapped := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(unwrapped) {
		return nil
	}
	// Reject spreads or computed keys because they could override `$eq` at runtime.
	for _, property := range unwrapped.Properties() {
		if (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)) ||
			ast.IsComputedPropertyName(property.Name()) {
			return nil
		}
	}
	var eqProperty *ast.Node
	properties := unwrapped.Properties()
	for index := len(properties) - 1; index >= 0; index-- {
		property := properties[index]
		if ast.IsPropertyAssignment(property) && !ast.IsComputedPropertyName(property.Name()) && property.Name().Text() == "$eq" {
			eqProperty = property
			break
		}
	}
	if eqProperty != nil && ast.IsPropertyAssignment(eqProperty) {
		return literalEqualityValue(eqProperty.Initializer())
	}
	return nil
}

func objectFiltersField(filter *ast.Node, field string, expectedValue any, typeChecker *checker.Checker, mongo bool) bool {
	matched := false
	for _, property := range filter.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return true
		}
		if ast.IsComputedPropertyName(property.Name()) {
			return true
		}
		if property.Name().Text() != field {
			continue
		}
		value := property.Name()
		if ast.IsPropertyAssignment(property) {
			value = property.Initializer()
		}
		var mongoLiteral any
		if mongo {
			mongoLiteral = mongoEqualityValue(value)
		}
		if mongoLiteral != nil {
			if expectedValue != nil && mongoLiteral != expectedValue {
				return false
			}
			matched = true
			continue
		}
		if ClassifyPredicateValue(value, typeChecker) != PredicateValueKindSingle {
			return false
		}
		literal := literalEqualityValue(value)
		if expectedValue != nil && literal != expectedValue {
			return false
		}
		matched = true
	}
	return matched
}

func termFiltersField(term model.FilterTerm, field string, expectedValue any, typeChecker *checker.Checker, mongo bool) bool {
	if term.Kind == model.FilterTermKindColumn {
		if !term.Equality || term.Name != field {
			return false
		}
		if expectedValue == nil {
			return true
		}
		return term.Value != nil && literalEqualityValue(term.Value) == expectedValue
	}
	if term.Kind == model.FilterTermKindNullPredicate {
		return false
	}
	filters := term.ReadableAlternatives
	if term.Kind == model.FilterTermKindObject {
		filters = []*ast.Node{term.Node}
	}
	for _, filter := range filters {
		if !objectFiltersField(filter, field, expectedValue, typeChecker, mongo) {
			return false
		}
	}
	return true
}

// FiltersField is filtersField of row-filter-keys.ts. expectedValue is a string, a float64, a bool or nil (undefined).
// An unseen predicate may already constrain the field. Visible alternatives can be checked in each branch.
func FiltersField(source model.RowSource, field string, expectedValue any, typeChecker *checker.Checker) bool {
	groups := filterGroups(source.Filters)
	mongo := source.Library == model.RowLibraryMongoDB || source.Library == model.RowLibraryMongoose
	if len(groups) == 0 {
		return false
	}
	for _, group := range groups {
		anyTerm := false
		for _, term := range group {
			if termFiltersField(term, field, expectedValue, typeChecker, mongo) {
				anyTerm = true
				break
			}
		}
		if !anyTerm {
			return false
		}
	}
	return true
}
