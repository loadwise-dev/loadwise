// Port of lib/performance/orm/predicate-values.ts.
package ormresolverslibrary

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

const scalarTypeFlags = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBigIntLike | checker.TypeFlagsBooleanLike

// Value types that compare as one database value even though TypeScript sees an object.
var singleValueObjectTypes = map[string]bool{
	"ObjectId":   true,
	"UUID":       true,
	"Date":       true,
	"Binary":     true,
	"Decimal128": true,
	"Long":       true,
	"Int32":      true,
	"Double":     true,
	"Timestamp":  true,
	"BSONRegExp": true,
	"Buffer":     true,
	"Uint8Array": true,
}

var operatorProperties = []string{"$in", "$nin", "$ne", "$gt", "$gte", "$lt", "$lte", "$regex", "$exists"}

// PredicateValueKind is PredicateValueKind of predicate-values.ts: how far a filter value is from one column value:
// `single` pins, `multi` cannot, `unknown` is unread.
type PredicateValueKind string

const (
	PredicateValueKindSingle  PredicateValueKind = "single"
	PredicateValueKindMulti   PredicateValueKind = "multi"
	PredicateValueKindUnknown PredicateValueKind = "unknown"
)

// An application class may reuse a standard or BSON name; only the standard library `Date` is a date.
func isStandardDate(typ *checker.Type, typeChecker *checker.Checker) bool {
	symbol := typ.Symbol()
	if symbol == nil || symbol.Name != "Date" {
		return false
	}
	declarations := symbol.Declarations
	if len(declarations) == 0 {
		return false
	}
	for _, declaration := range declarations {
		if !rule.IsDefaultLibrary(typeChecker, ast.GetSourceFileOfNode(declaration)) {
			return false
		}
	}
	return true
}

func classifyPredicateType(typ *checker.Type, typeChecker *checker.Checker) PredicateValueKind {
	if typ.Flags()&scalarTypeFlags != 0 {
		return PredicateValueKindSingle
	}
	if typ.IsUnion() && len(typ.Types()) > 0 {
		kinds := classifyMembers(typ, typeChecker)
		if everyKind(kinds, PredicateValueKindSingle) {
			return PredicateValueKindSingle
		}
		if someKind(kinds, PredicateValueKindMulti) {
			return PredicateValueKindMulti
		}
		return PredicateValueKindUnknown
	}
	if typ.Flags()&checker.TypeFlagsIntersection != 0 && len(typ.Types()) > 0 {
		kinds := classifyMembers(typ, typeChecker)
		if someKind(kinds, PredicateValueKindSingle) {
			return PredicateValueKindSingle
		}
		if someKind(kinds, PredicateValueKindMulti) {
			return PredicateValueKindMulti
		}
		return PredicateValueKindUnknown
	}
	if typ.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown|checker.TypeFlagsUndefined|checker.TypeFlagsNull) != 0 {
		return PredicateValueKindMulti
	}
	if typ.Flags()&checker.TypeFlagsTypeParameter != 0 {
		return PredicateValueKindUnknown
	}
	// `type.getSymbol()?.name ?? type.aliasSymbol?.name`
	symbolName, hasSymbolName := "", false
	if symbol := typ.Symbol(); symbol != nil {
		symbolName, hasSymbolName = symbol.Name, true
	} else if alias := typ.Alias(); alias != nil && alias.Symbol() != nil {
		symbolName, hasSymbolName = alias.Symbol().Name, true
	}
	if symbolName == "Date" && !isStandardDate(typ, typeChecker) {
		return PredicateValueKindUnknown
	}
	if hasSymbolName && symbolName != "" && singleValueObjectTypes[symbolName] {
		return PredicateValueKindSingle
	}
	if typeChecker.IsArrayType(typ) || checker.IsTupleType(typ) {
		return PredicateValueKindMulti
	}
	if typ.Flags()&checker.TypeFlagsObject != 0 && (symbolName == ast.InternalSymbolNameType || hasOperatorProperty(typ, typeChecker)) {
		return PredicateValueKindMulti
	}
	return PredicateValueKindUnknown
}

func classifyMembers(typ *checker.Type, typeChecker *checker.Checker) []PredicateValueKind {
	kinds := make([]PredicateValueKind, 0, len(typ.Types()))
	for _, member := range typ.Types() {
		kinds = append(kinds, classifyPredicateType(member, typeChecker))
	}
	return kinds
}

func everyKind(kinds []PredicateValueKind, wanted PredicateValueKind) bool {
	for _, kind := range kinds {
		if kind != wanted {
			return false
		}
	}
	return true
}

func someKind(kinds []PredicateValueKind, wanted PredicateValueKind) bool {
	for _, kind := range kinds {
		if kind == wanted {
			return true
		}
	}
	return false
}

func hasOperatorProperty(typ *checker.Type, typeChecker *checker.Checker) bool {
	for _, property := range operatorProperties {
		if typeChecker.GetPropertyOfType(typ, property) != nil {
			return true
		}
	}
	return false
}

// ClassifyPredicateValue is classifyPredicateValue of predicate-values.ts: the kinds of value a query's filter compares
// against a column. `undefined` is `multi` because TypeORM drops it from a `where`, which leaves every row eligible.
func ClassifyPredicateValue(expression *ast.Node, typeChecker *checker.Checker) PredicateValueKind {
	value := ast.SkipOuterExpressions(expression, ast.OEKAll)
	if ast.IsObjectLiteralExpression(value) || ast.IsArrayLiteralExpression(value) {
		return PredicateValueKindMulti
	}
	return classifyPredicateType(typeChecker.GetTypeAtLocation(value), typeChecker)
}
