// Port of lib/performance/schema/query-site-support.ts.
package schemadrizzle

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// ConditionProperty is a PropertyAssignment or ShorthandPropertyAssignment node.
type ConditionProperty = *ast.Node

// ConditionTarget is the first parameter of addCondition (an unexported interface in the TypeScript, exported here
// because callers in other packages build it).
type ConditionTarget struct {
	Site   *model.QuerySite
	Table  *model.SchemaTable
	Column string
	Kind   model.ConditionKind
	Node   *ast.Node
}

// ConditionExtra is the optional second parameter of addCondition (nil when omitted). Empty strings and false stand
// for the missing keys.
type ConditionExtra struct {
	Operator    string
	Expression  string
	Insensitive bool
}

var scalarFlags = []checker.TypeFlags{
	checker.TypeFlagsStringLike,
	checker.TypeFlagsNumberLike,
	checker.TypeFlagsBooleanLike,
	checker.TypeFlagsBigIntLike,
	checker.TypeFlagsEnum | checker.TypeFlagsEnumLiteral, // EnumLike
	checker.TypeFlagsNull,
	checker.TypeFlagsUndefined,
	checker.TypeFlagsVoid,
}

func NewSite(orm model.SchemaOrm, node *ast.Node) *model.QuerySite {
	return &model.QuerySite{Orm: orm, Node: node, Conditions: []model.QueryCondition{}, Limited: false, Uncertain: false}
}

func isScalarType(candidate *checker.Type) bool {
	if candidate.IsUnion() {
		for _, member := range candidate.Types() {
			if !isScalarType(member) {
				return false
			}
		}
		return true
	}
	for _, flag := range scalarFlags {
		if candidate.Flags()&flag != 0 {
			return true
		}
	}
	symbol := candidate.Symbol()
	return symbol != nil && symbol.Name == "Date"
}

// IsScalarValue: a value compared by equality: a literal, or an expression whose type is a primitive or a Date.
func IsScalarValue(node *ast.Node, checker *checker.Checker) bool {
	value := sharedmisc.UnwrapExpression(node)
	if ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || ast.IsTemplateExpression(value) {
		return true
	}
	if value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword {
		return true
	}
	if ast.IsObjectLiteralExpression(value) || ast.IsArrayLiteralExpression(value) {
		return false
	}
	return isScalarType(checker.GetTypeAtLocation(value))
}

func IsNullLiteral(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	return value != nil && value.Kind == ast.KindNullKeyword
}

// literalText is the text of a string or the head of a template; false when undefined.
func literalText(node *ast.Node) (string, bool) {
	value := sharedmisc.UnwrapExpression(node)
	if value == nil {
		return "", false
	}
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	if ast.IsTemplateExpression(value) {
		return value.AsTemplateExpression().Head.Text() + "…", true
	}
	return "", false
}

// leadingWildcard: `'%term'`, “ `%${term}%` “ -> true; a pattern whose start is unknown -> (false, false).
func leadingWildcard(node *ast.Node) (wildcard bool, known bool) {
	text, ok := literalText(node)
	if !ok {
		return false, false
	}
	return strings.HasPrefix(text, "%") || strings.HasPrefix(text, "_"), true
}

func AddCondition(target ConditionTarget, extra *ConditionExtra) {
	if !target.Table.Columns.Has(target.Column) {
		target.Site.Uncertain = true
		return
	}
	condition := model.QueryCondition{
		ColumnReference: model.ColumnReference{Table: target.Table, Column: target.Column},
		Kind:            target.Kind,
		Node:            target.Node,
	}
	if extra != nil {
		condition.Operator = extra.Operator
		condition.Expression = extra.Expression
		condition.Insensitive = extra.Insensitive
	}
	target.Site.Conditions = append(target.Site.Conditions, condition)
}

type FieldTarget struct {
	Site   *model.QuerySite
	Table  *model.SchemaTable
	Column string
	Node   *ast.Node
}
