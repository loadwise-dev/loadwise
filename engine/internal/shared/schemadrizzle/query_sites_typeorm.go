// Port of lib/performance/schema/query-sites-typeorm.ts.
package schemadrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var typeormOptionReads = map[string]bool{"find": true, "findOne": true, "findOneOrFail": true, "findAndCount": true, "count": true, "exists": true, "exist": true}
var typeormWhereReads = map[string]bool{"findBy": true, "findOneBy": true, "findOneByOrFail": true, "findAndCountBy": true, "countBy": true, "existsBy": true}
var typeormLimited = map[string]bool{
	"findOne":         true,
	"findOneOrFail":   true,
	"findOneBy":       true,
	"findOneByOrFail": true,
	"exists":          true,
	"exist":           true,
	"existsBy":        true,
}
var typeormOperators = map[string]model.ConditionKind{
	"In":               model.ConditionKindIn,
	"MoreThan":         model.ConditionKindRange,
	"MoreThanOrEqual":  model.ConditionKindRange,
	"LessThan":         model.ConditionKindRange,
	"LessThanOrEqual":  model.ConditionKindRange,
	"Between":          model.ConditionKindRange,
	"Equal":            model.ConditionKindEq,
	"IsNull":           model.ConditionKindNull,
	"Not":              model.ConditionKindOther,
	"ArrayContains":    model.ConditionKindOther,
	"ArrayContainedBy": model.ConditionKindOther,
	"ArrayOverlap":     model.ConditionKindOther,
}

// RepositoryEntity: `this.repo` typed `Repository<User>`, a variable from `getRepository(User)`, or
// `getRepository(User)` itself. Nil where TypeScript returns undefined.
func RepositoryEntity(receiver *ast.Node, checker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(receiver)
	if ast.IsCallExpression(value) {
		if name, ok := perfanalysis.CalleeName(value); ok && name == "getRepository" {
			return argumentAt(tsx.Arguments(value), 0)
		}
	}
	symbol := perfanalysis.ResolvedSymbol(value, checker)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
		if declaration == nil && len(symbol.Declarations) > 0 {
			declaration = symbol.Declarations[0]
		}
	}
	if declaration == nil {
		return nil
	}
	declaredType := perfanalysis.DeclaredTypeOf(declaration)
	if declaredType != nil && ast.IsTypeReferenceNode(declaredType) && len(declaredType.TypeArguments()) == 1 {
		argument := declaredType.TypeArguments()[0]
		if ast.IsTypeReferenceNode(argument) {
			return argument.AsTypeReferenceNode().TypeName
		}
	}
	initializer := sharedmisc.UnwrapExpression(perfanalysis.DeclarationInitializer(declaration))
	if initializer != nil && ast.IsCallExpression(initializer) {
		if name, ok := perfanalysis.CalleeName(initializer); ok && name == "getRepository" {
			return argumentAt(tsx.Arguments(initializer), 0)
		}
	}
	return nil
}

func typeormValue(site *model.QuerySite, table *model.SchemaTable, column string, property ConditionProperty, typeChecker *checker.Checker) {
	var node *ast.Node
	if ast.IsShorthandPropertyAssignment(property) {
		node = property.Name()
	} else {
		node = property.Initializer()
	}
	value := sharedmisc.UnwrapExpression(node)
	if IsNullLiteral(value) {
		AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindNull, Node: property.Name()}, nil)
		return
	}
	if ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) {
		if !declaredInPackage(value.Expression(), typeChecker, []string{"typeorm"}) {
			if IsScalarValue(value, typeChecker) {
				AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindEq, Node: property.Name()}, nil)
			} else {
				site.Uncertain = true
			}
			return
		}
		symbol := perfanalysis.ResolvedSymbol(value.Expression(), typeChecker)
		if symbol == nil {
			site.Uncertain = true
			return
		}
		operator := symbol.Name
		if operator == "Like" || operator == "ILike" {
			wildcard, known := leadingWildcard(argumentAt(tsx.Arguments(value), 0))
			if !known {
				site.Uncertain = true
			} else if wildcard {
				AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindPattern, Node: property.Name()},
					&ConditionExtra{Operator: operator, Insensitive: operator == "ILike"})
			} else {
				AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindOther, Node: property.Name()}, nil)
			}
		} else if kind, ok := typeormOperators[operator]; ok {
			AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: kind, Node: property.Name()}, nil)
		} else {
			site.Uncertain = true
		}
		return
	}
	if IsScalarValue(value, typeChecker) {
		AddCondition(ConditionTarget{Site: site, Table: table, Column: column, Kind: model.ConditionKindEq, Node: property.Name()}, nil)
	} else {
		site.Uncertain = true
	}
}

func typeormWhere(site *model.QuerySite, table *model.SchemaTable, where *ast.Node, typeChecker *checker.Checker) {
	object := sharedmisc.UnwrapExpression(where)
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		site.Uncertain = true
		return
	}
	for _, property := range object.Properties() {
		column, _ := perfanalysis.PropertyName(property)
		if column == "" || (!ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property)) {
			site.Uncertain = true
			continue
		}
		declared, found := table.Columns.Get(column)
		if !found || declared.Type == "relation" {
			site.Uncertain = true
		} else {
			typeormValue(site, table, column, property, typeChecker)
		}
	}
}

// typeormOrder is the order of a find; false where TypeScript returns null.
func typeormOrder(table *model.SchemaTable, order *ast.Node) ([]model.QueryOrderEntry, bool) {
	object := sharedmisc.UnwrapExpression(order)
	if !ast.IsObjectLiteralExpression(object) {
		return nil, false
	}
	columns := []model.QueryOrderEntry{}
	for _, property := range object.Properties() {
		column, ok := perfanalysis.PropertyName(property)
		if !ast.IsPropertyAssignment(property) || !ok || !table.Columns.Has(column) {
			return nil, false
		}
		direction := sharedmisc.UnwrapExpression(property.Initializer())
		if !ast.IsStringLiteralLike(direction) && !ast.IsNumericLiteral(direction) {
			return nil, false
		}
		columns = append(columns, model.QueryOrderEntry{ColumnReference: model.ColumnReference{Table: table, Column: column}, Node: property.Name()})
	}
	return columns, true
}

func TypeormSite(call *ast.Node, checker *checker.Checker) *model.QuerySite {
	access := call.Expression()
	if !ast.IsPropertyAccessExpression(access) {
		return nil
	}
	method := access.Name().Text()
	if !typeormOptionReads[method] && !typeormWhereReads[method] {
		return nil
	}
	if !declaredInPackage(access, checker, []string{"typeorm"}) {
		return nil
	}
	var owner *ast.Node
	if symbol := perfanalysis.ResolvedSymbol(access, checker); symbol != nil && len(symbol.Declarations) > 0 {
		owner = tsx.Parent(symbol.Declarations[0])
	}
	ownerName := ""
	if owner != nil && ast.IsClassDeclaration(owner) && owner.Name() != nil {
		ownerName = owner.Name().Text()
	}
	arguments := append([]*ast.Node{}, tsx.Arguments(call)...)
	var entity *ast.Node
	if ownerName == "EntityManager" {
		if len(arguments) > 0 {
			entity, arguments = arguments[0], arguments[1:]
		}
	} else if ownerName == "BaseEntity" {
		entity = access.Expression()
	} else {
		entity = RepositoryEntity(access.Expression(), checker)
	}
	var table *model.SchemaTable
	if entity != nil {
		table = TypeormTableOf(entity, checker)
	}
	if table == nil {
		return nil
	}
	site := NewSite(model.SchemaOrmTypeorm, access.Name())
	site.Table = table
	site.Limited = typeormLimited[method]
	if typeormWhereReads[method] {
		typeormWhere(site, table, argumentAt(arguments, 0), checker)
		return site
	}
	options := sharedmisc.UnwrapExpression(argumentAt(arguments, 0))
	if options == nil || coresyntaxast.IsUnshadowedGlobal(options, "undefined", checker) {
		return site
	}
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	readTypeormFindOptions(options, site, table, checker)
	return site
}

func readTypeormFindOptions(options *ast.Node, site *model.QuerySite, table *model.SchemaTable, typeChecker *checker.Checker) {
	for _, property := range options.Properties() {
		name, _ := perfanalysis.PropertyName(property)
		if name == "" || !ast.IsPropertyAssignment(property) {
			site.Uncertain = true
		} else if name == "where" {
			typeormWhere(site, table, property.Initializer(), typeChecker)
		} else if name == "order" {
			entries, ok := typeormOrder(table, property.Initializer())
			site.Order = model.QueryOrder{Seen: true, Unreadable: !ok, Entries: entries}
		} else if name == "take" {
			site.Limited = true
		} else if name == "relations" || name == "join" {
			site.Joins = intPointer(1)
		}
	}
}
