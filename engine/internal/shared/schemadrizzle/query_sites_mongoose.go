// Port of lib/performance/schema/query-sites-mongoose.ts.
package schemadrizzle

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var mongooseReads = map[string]bool{"find": true, "findOne": true, "countDocuments": true, "exists": true, "updateMany": true, "deleteMany": true}
var mongooseChain = map[string]bool{"sort": true, "limit": true, "skip": true, "lean": true, "select": true, "populate": true, "session": true, "exec": true}
var mongoOperators = map[string]model.ConditionKind{
	"$eq":     model.ConditionKindEq,
	"$in":     model.ConditionKindIn,
	"$gt":     model.ConditionKindRange,
	"$gte":    model.ConditionKindRange,
	"$lt":     model.ConditionKindRange,
	"$lte":    model.ConditionKindRange,
	"$ne":     model.ConditionKindOther,
	"$nin":    model.ConditionKindOther,
	"$exists": model.ConditionKindOther,
	"$not":    model.ConditionKindOther,
}

// regexIsUnanchored is nil where TypeScript returns undefined.
func regexIsUnanchored(node *ast.Node) *bool {
	value := sharedmisc.UnwrapExpression(node)
	if value != nil && value.Kind == ast.KindRegularExpressionLiteral {
		text := value.Text()
		flags := text[strings.LastIndex(text, "/")+1:]
		return boolPointer(!strings.HasPrefix(text, "/^") || strings.Contains(flags, "i"))
	}
	if value != nil && ast.IsNewExpression(value) && ast.IsIdentifier(value.Expression()) && value.Expression().Text() == "RegExp" {
		arguments := tsx.Arguments(value)
		if flags, ok := perfanalysis.StringValue(argumentAt(arguments, 1)); ok && strings.Contains(flags, "i") {
			return boolPointer(true)
		}
		source, ok := literalText(argumentAt(arguments, 0))
		if !ok {
			return nil
		}
		return boolPointer(!strings.HasPrefix(source, "^"))
	}
	return nil
}

func addMongoRegex(target FieldTarget, operators *jskit.Map[string, *ast.Node]) {
	regexNode, _ := operators.Get("$regex")
	optionsNode, _ := operators.Get("$options")
	options, hasOptions := perfanalysis.StringValue(optionsNode)
	regexText, hasRegexText := literalText(regexNode)
	source := regexIsUnanchored(regexNode)
	if source == nil && hasRegexText {
		source = boolPointer(!strings.HasPrefix(regexText, "^"))
	}
	unanchored := source
	if hasOptions && strings.Contains(options, "i") {
		unanchored = boolPointer(true)
	}
	if unanchored == nil {
		target.Site.Uncertain = true
	} else {
		kind := model.ConditionKindOther
		if *unanchored {
			kind = model.ConditionKindPattern
		}
		AddCondition(ConditionTarget{Site: target.Site, Table: target.Table, Column: target.Column, Kind: kind, Node: target.Node}, &ConditionExtra{Operator: "regex"})
	}
	operators.Delete("$regex")
	operators.Delete("$options")
}

func mongoValue(site *model.QuerySite, table *model.SchemaTable, column string, property ConditionProperty, typeChecker *checker.Checker) {
	var node *ast.Node
	if ast.IsShorthandPropertyAssignment(property) {
		node = property.Name()
	} else {
		node = property.Initializer()
	}
	value := sharedmisc.UnwrapExpression(node)
	regex := regexIsUnanchored(value)
	if regex != nil || value.Kind == ast.KindRegularExpressionLiteral {
		kind := model.ConditionKindOther
		if regex != nil && *regex {
			kind = model.ConditionKindPattern
		}
		AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: kind, Node: property.Name()}, &ConditionExtra{Operator: "regex"})
		return
	}
	if IsNullLiteral(value) {
		AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindNull, Node: property.Name()}, nil)
		return
	}
	if !ast.IsObjectLiteralExpression(value) {
		if IsScalarValue(value, typeChecker) {
			AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindEq, Node: property.Name()}, nil)
		} else {
			site.Uncertain = true
		}
		return
	}
	operators := jskit.NewMap[string, *ast.Node]()
	for _, operator := range value.Properties() {
		name := ""
		if ast.IsPropertyAssignment(operator) {
			name, _ = perfanalysis.PropertyName(operator)
		}
		if name == "" || !ast.IsPropertyAssignment(operator) {
			site.Uncertain = true
			return
		}
		operators.Set(name, operator.Initializer())
	}
	if operators.Has("$regex") {
		addMongoRegex(FieldTarget{Site: site, Table: table, Column: column, Node: property.Name()}, operators)
	}
	for _, name := range operators.Keys() {
		if kind, ok := mongoOperators[name]; ok {
			AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: kind, Node: property.Name()}, nil)
		} else {
			site.Uncertain = true
		}
	}
}

func mongoFilter(site *model.QuerySite, table *model.SchemaTable, filter *ast.Node, typeChecker *checker.Checker) {
	object := sharedmisc.UnwrapExpression(filter)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		site.Uncertain = true
		return
	}
	for _, property := range object.Properties() {
		column, _ := perfanalysis.PropertyName(property)
		if column == "" || (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)) {
			site.Uncertain = true
		} else if !table.Columns.Has(column) {
			site.Uncertain = true
		} else {
			mongoValue(site, table, column, property, typeChecker)
		}
	}
}

// mongoSort is the sort order; false where TypeScript returns null.
func mongoSort(table *model.SchemaTable, spec *ast.Node) ([]model.QueryOrderEntry, bool) {
	object := sharedmisc.UnwrapExpression(spec)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil, false
	}
	columns := []model.QueryOrderEntry{}
	for _, property := range object.Properties() {
		column, ok := perfanalysis.PropertyName(property)
		if !ast.IsPropertyAssignment(property) || !ok || !table.Columns.Has(column) {
			return nil, false
		}
		columns = append(columns, model.QueryOrderEntry{ColumnReference: model.ColumnReference{Table: table, Column: column}, Node: property.Name()})
	}
	return columns, true
}

func MongooseSite(call *ast.Node, checker *checker.Checker) *model.QuerySite {
	access := call.Expression()
	if !ast.IsPropertyAccessExpression(access) || !mongooseReads[access.Name().Text()] {
		return nil
	}
	if !declaredInPackage(access, checker, []string{"mongoose"}) {
		return nil
	}
	table := MongooseTableOf(access.Expression(), checker)
	if table == nil {
		return nil
	}
	site := NewSite(model.SchemaOrmMongoose, access.Name())
	site.Limited = access.Name().Text() == "findOne" || access.Name().Text() == "exists"
	arguments := tsx.Arguments(call)
	if len(arguments) > 0 {
		mongoFilter(site, table, arguments[0], checker)
	}
	current := call
	for ast.IsPropertyAccessExpression(tsx.Parent(current)) && ast.IsCallExpression(tsx.Parent(tsx.Parent(current))) {
		name := tsx.Parent(current).Name().Text()
		if !mongooseChain[name] {
			break
		}
		step := tsx.Parent(tsx.Parent(current))
		if name == "sort" {
			entries, ok := mongoSort(table, argumentAt(tsx.Arguments(step), 0))
			site.Order = model.QueryOrder{Seen: true, Unreadable: !ok, Entries: entries}
		} else if name == "limit" {
			site.Limited = true
		} else if name == "populate" {
			site.Joins = intPointer(1)
		}
		current = step
	}
	return site
}
