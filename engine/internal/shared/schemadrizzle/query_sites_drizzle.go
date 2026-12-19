// Port of lib/performance/schema/query-sites-drizzle.ts.
package schemadrizzle

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

type drizzleOperand struct {
	model.ColumnReference
	// expression is "" when undefined.
	expression string
}

type drizzleStep struct {
	name string
	call *ast.Node
}

var drizzleComparisons = map[string]model.ConditionKind{
	"eq":             model.ConditionKindEq,
	"inArray":        model.ConditionKindIn,
	"gt":             model.ConditionKindRange,
	"gte":            model.ConditionKindRange,
	"lt":             model.ConditionKindRange,
	"lte":            model.ConditionKindRange,
	"between":        model.ConditionKindRange,
	"isNull":         model.ConditionKindNull,
	"ne":             model.ConditionKindOther,
	"notInArray":     model.ConditionKindOther,
	"isNotNull":      model.ConditionKindOther,
	"notLike":        model.ConditionKindOther,
	"notIlike":       model.ConditionKindOther,
	"arrayContains":  model.ConditionKindOther,
	"arrayContained": model.ConditionKindOther,
	"arrayOverlaps":  model.ConditionKindOther,
}
var drizzleSteps = map[string]bool{
	"from":      true,
	"where":     true,
	"orderBy":   true,
	"limit":     true,
	"offset":    true,
	"innerJoin": true,
	"leftJoin":  true,
	"rightJoin": true,
	"fullJoin":  true,
	"set":       true,
	"returning": true,
	"execute":   true,
	"then":      true,
	"groupBy":   true,
	"having":    true,
	"for":       true,
	"$dynamic":  true,
	"prepare":   true,
}
var drizzleJoins = map[string]bool{"innerJoin": true, "leftJoin": true, "rightJoin": true, "fullJoin": true}
var expressionFunctions = map[string]bool{"lower": true, "upper": true, "date": true, "coalesce": true, "trim": true}

var sqlFunctionHead = jsre.MustCompile(`^(\w+)\($`, "")
var sqlFunctionTail = jsre.MustCompile(`^(?:,[^()]*)?\)$`, "")
var sqlCastTail = jsre.MustCompile(`^::\w+$`, "")

func drizzleOperandOf(node *ast.Node, typeChecker *checker.Checker) *drizzleOperand {
	value := sharedmisc.UnwrapExpression(node)
	if reference := DrizzleColumn(value, typeChecker); reference != nil {
		return &drizzleOperand{ColumnReference: *reference}
	}
	if !ast.IsTaggedTemplateExpression(value) || !ast.IsIdentifier(value.AsTaggedTemplateExpression().Tag) ||
		value.AsTaggedTemplateExpression().Tag.Text() != "sql" {
		return nil
	}
	if !declaredInPackage(value.AsTaggedTemplateExpression().Tag, typeChecker, []string{"drizzle-orm"}) {
		return nil
	}
	// sql`lower(${users.email})` or sql`${orders.createdAt}::date`.
	template := value.AsTaggedTemplateExpression().Template
	if !ast.IsTemplateExpression(template) || len(template.AsTemplateExpression().TemplateSpans.Nodes) != 1 {
		return nil
	}
	span := template.AsTemplateExpression().TemplateSpans.Nodes[0].AsTemplateSpan()
	inner := DrizzleColumn(span.Expression, typeChecker)
	if inner == nil {
		return nil
	}
	columnName := inner.Column
	if declared, ok := inner.Table.Columns.Get(inner.Column); ok {
		columnName = declared.DbName
	}
	head := jskit.Trim(template.AsTemplateExpression().Head.Text())
	tail := jskit.Trim(span.Literal.Text())
	call := sqlFunctionHead.Exec(head)
	if call != nil {
		functionName, _ := call.Group(1)
		lowered := jskit.ToLowerCase(functionName)
		if expressionFunctions[lowered] && sqlFunctionTail.Test(tail) {
			return &drizzleOperand{ColumnReference: *inner, expression: lowered + "(" + columnName + jskit.Slice(tail, 0, jskit.Length(tail)-1) + ")"}
		}
	}
	if head == "" && sqlCastTail.Test(tail) {
		return &drizzleOperand{ColumnReference: *inner, expression: columnName + tail}
	}
	return nil
}

func drizzleConditional(site *model.QuerySite, value *ast.Node, typeChecker *checker.Checker) {
	// `filter ? eq(...) : undefined` adds the conjunct only sometimes; treat it as present.
	branches := []*ast.Node{}
	for _, branch := range []*ast.Node{value.AsConditionalExpression().WhenTrue, value.AsConditionalExpression().WhenFalse} {
		inner := sharedmisc.UnwrapExpression(branch)
		if inner.Kind != ast.KindUndefinedKeyword && !(ast.IsIdentifier(inner) && inner.Text() == "undefined") {
			branches = append(branches, branch)
		}
	}
	if len(branches) != 1 {
		site.Uncertain = true
	} else {
		drizzleCondition(site, branches[0], typeChecker)
	}
}

func drizzleOperatorCondition(site *model.QuerySite, value *ast.Node, name string, left *drizzleOperand, typeChecker *checker.Checker) {
	arguments := tsx.Arguments(value)
	// Unary operators such as isNull() have no right-hand side.
	if len(arguments) > 1 && DrizzleColumn(arguments[1], typeChecker) != nil {
		// A column compared with another column is a join predicate; it does not narrow on its own.
		AddCondition(ConditionTarget{Site: site, Table: left.Table, Column: left.Column, Kind: model.ConditionKindOther, Node: value}, nil)
		return
	}
	if left.expression != "" {
		if name == "eq" || name == "inArray" || drizzleComparisons[name] == model.ConditionKindRange {
			AddCondition(ConditionTarget{Site: site, Table: left.Table, Column: left.Column, Kind: model.ConditionKindExpression, Node: value},
				&ConditionExtra{Expression: left.expression})
		} else {
			site.Uncertain = true
		}
		return
	}
	if name == "like" || name == "ilike" {
		wildcard, known := leadingWildcard(argumentAt(arguments, 1))
		if !known {
			site.Uncertain = true
		} else if wildcard {
			AddCondition(ConditionTarget{Site: site, Table: left.Table, Column: left.Column, Kind: model.ConditionKindPattern, Node: value},
				&ConditionExtra{Operator: name, Insensitive: name == "ilike"})
		} else {
			AddCondition(ConditionTarget{Site: site, Table: left.Table, Column: left.Column, Kind: model.ConditionKindOther, Node: value}, nil)
		}
		return
	}
	if kind, ok := drizzleComparisons[name]; ok {
		AddCondition(ConditionTarget{Site: site, Table: left.Table, Column: left.Column, Kind: kind, Node: value}, nil)
	} else {
		site.Uncertain = true
	}
}

func drizzleCondition(site *model.QuerySite, node *ast.Node, typeChecker *checker.Checker) {
	value := sharedmisc.UnwrapExpression(node)
	if value == nil || value.Kind == ast.KindUndefinedKeyword {
		return
	}
	if ast.IsConditionalExpression(value) {
		drizzleConditional(site, value, typeChecker)
		return
	}
	if !ast.IsCallExpression(value) || !ast.IsIdentifier(value.Expression()) {
		site.Uncertain = true
		return
	}
	if !declaredInPackage(value.Expression(), typeChecker, []string{"drizzle-orm"}) {
		site.Uncertain = true
		return
	}
	symbol := perfanalysis.ResolvedSymbol(value.Expression(), typeChecker)
	if symbol == nil {
		site.Uncertain = true
		return
	}
	name := symbol.Name
	arguments := tsx.Arguments(value)
	if name == "and" {
		hasSpread := false
		for _, argument := range arguments {
			if ast.IsSpreadElement(argument) {
				hasSpread = true
				break
			}
		}
		if hasSpread {
			site.Uncertain = true
		} else {
			for _, argument := range arguments {
				drizzleCondition(site, argument, typeChecker)
			}
		}
		return
	}
	left := drizzleOperandOf(argumentAt(arguments, 0), typeChecker)
	if left == nil {
		site.Uncertain = true
		return
	}
	drizzleOperatorCondition(site, value, name, left, typeChecker)
}

// drizzleOrder is the order of an orderBy; false where TypeScript returns null.
func drizzleOrder(arguments []*ast.Node, typeChecker *checker.Checker) ([]model.QueryOrderEntry, bool) {
	order := []model.QueryOrderEntry{}
	for _, argument := range arguments {
		value := sharedmisc.UnwrapExpression(argument)
		if ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) {
			symbolName := ""
			if symbol := perfanalysis.ResolvedSymbol(value.Expression(), typeChecker); symbol != nil {
				symbolName = symbol.Name
			}
			if (symbolName == "asc" || symbolName == "desc") &&
				declaredInPackage(value.Expression(), typeChecker, []string{"drizzle-orm"}) {
				value = sharedmisc.UnwrapExpression(argumentAt(tsx.Arguments(value), 0))
			}
		}
		reference := DrizzleColumn(value, typeChecker)
		if reference == nil {
			return nil, false
		}
		order = append(order, model.QueryOrderEntry{ColumnReference: *reference, Node: argument})
	}
	return order, true
}

// drizzleChainAbove is the builder chain above a drizzle root call:
// `db.select().from(t).where(...).orderBy(...).limit(1)`; false where TypeScript returns undefined.
func drizzleChainAbove(root *ast.Node) ([]drizzleStep, bool) {
	steps := []drizzleStep{}
	current := root
	for ast.IsPropertyAccessExpression(tsx.Parent(current)) && tsx.Parent(current).Expression() == current {
		call := tsx.Parent(tsx.Parent(current))
		if !ast.IsCallExpression(call) || call.Expression() != tsx.Parent(current) {
			break
		}
		name := tsx.Parent(current).Name().Text()
		if !drizzleSteps[name] {
			return nil, false
		}
		steps = append(steps, drizzleStep{name: name, call: call})
		current = call
	}
	return steps, true
}

func DrizzleSite(call *ast.Node, checker *checker.Checker) *model.QuerySite {
	name, _ := perfanalysis.CalleeName(call)
	if name != "from" && name != "update" && name != "delete" {
		return nil
	}
	if !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil
	}
	if !declaredInPackage(call.Expression(), checker, []string{"drizzle-orm"}) {
		return nil
	}
	table := DrizzleTable(argumentAt(tsx.Arguments(call), 0), checker)
	if table == nil {
		return nil
	}
	steps, ok := drizzleChainAbove(call)
	if !ok {
		return nil
	}
	site := NewSite(model.SchemaOrmDrizzle, call.Expression().Name())
	site.Tables = []*model.SchemaTable{table}
	for _, step := range steps {
		stepArguments := tsx.Arguments(step.call)
		if step.name == "where" {
			drizzleCondition(site, argumentAt(stepArguments, 0), checker)
		} else if step.name == "orderBy" {
			entries, readable := drizzleOrder(stepArguments, checker)
			site.Order = model.QueryOrder{Seen: true, Unreadable: !readable, Entries: entries}
		} else if step.name == "limit" {
			site.Limited = true
		} else if drizzleJoins[step.name] {
			joined := DrizzleTable(argumentAt(stepArguments, 0), checker)
			if joined == nil {
				site.Uncertain = true
			} else {
				site.Tables = append(site.Tables, joined)
			}
			joins := 1
			if site.Joins != nil {
				joins = *site.Joins + 1
			}
			site.Joins = &joins
		} else if step.name == "groupBy" || step.name == "having" {
			site.Uncertain = true
		}
	}
	return site
}
