// Port of lib/performance/orm/typeorm-projection.ts.
package ormtypeorm

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Whether a @Column is loaded by default, and whether its type is a wide one (text, json, blob).
type columnInfoResult struct {
	selected bool
	wide     bool
}

// The selected, wide and primary column names of an entity and the entities it extends.
type entityColumnsResult struct {
	columns *jskit.Set[string]
	wide    *jskit.Set[string]
	primary *jskit.Set[string]
}

// The columns collected so far plus every property name already seen across the class chain.
type columnCollection struct {
	entityColumnsResult
	properties *jskit.Set[string]
}

// The entity a row mapper reads and the column names it keeps.
type mappedColumnsResult struct {
	entity *ast.Node
	names  *jskit.Set[string]
}

// WideTypes is wideTypes.
var WideTypes = jskit.NewSet(
	"text",
	"mediumtext",
	"longtext",
	"json",
	"jsonb",
	"simple-json",
	"blob",
	"mediumblob",
	"longblob",
	"bytea",
	"clob",
	"nclob",
)

var columnKinds = jskit.NewSet("Column", "PrimaryColumn", "PrimaryGeneratedColumn",
	"CreateDateColumn", "UpdateDateColumn", "DeleteDateColumn", "VersionColumn")
var schemaMetadata = jskit.NewSet("Entity", "Index", "Check", "Unique")

const scalarFlags = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike |
	checker.TypeFlagsBigIntLike | checker.TypeFlagsNull | checker.TypeFlagsUndefined

func decoratorName(call *ast.Node, typeChecker *checker.Checker) string {
	name := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(name) {
		name = name.Name()
	}
	if !ast.IsIdentifier(name) {
		return ""
	}
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil || len(symbol.Declarations) == 0 {
		return ""
	}
	for _, declaration := range symbol.Declarations {
		file := ast.GetSourceFileOfNode(declaration)
		// TypeORM forks published under a scope, such as @n8n/typeorm, declare the same decorators.
		segments := strings.Split(system.NormalizeSlashes(file.FileName()), "/node_modules/")
		if !file.IsDeclarationFile || len(segments) <= 1 || !relcore.IsTypeormPackage(system.PackageNameOf(segments[len(segments)-1])) {
			return ""
		}
	}
	return symbol.Name
}

func columnInfo(call *ast.Node) *columnInfoResult {
	var columnType string
	selected := true
	for _, rawArgument := range tsx.Arguments(call) {
		argument := tsx.Unreparse(rawArgument)
		if ast.IsStringLiteralLike(argument) {
			columnType = argument.Text()
			continue
		}
		if !ast.IsObjectLiteralExpression(argument) {
			return nil
		}
		for _, property := range argument.Properties() {
			if !ast.IsPropertyAssignment(property) || !(ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name())) {
				return nil
			}
			initializer := tsx.Unreparse(property.Initializer())
			switch property.Name().Text() {
			case "transformer", "asExpression", "primary":
				return nil
			case "type":
				if ast.IsStringLiteralLike(initializer) {
					columnType = initializer.Text()
				}
			case "select":
				// A wrapped literal such as select: false as const is the same option value.
				selected = skipOuterExpressions(initializer).Kind == ast.KindTrueKeyword
			}
		}
	}
	return &columnInfoResult{selected: selected, wide: WideTypes.Has(columnType)}
}

// Reads the class decorators. The second result is false when one is not schema metadata.
func hasEntityDecorator(entity *ast.Node, typeChecker *checker.Checker) (bool, bool) {
	found := false
	for _, modifier := range entity.Decorators() {
		expression := tsx.Unreparse(modifier.Expression())
		if !ast.IsCallExpression(expression) {
			return false, false
		}
		name := decoratorName(expression, typeChecker)
		if !schemaMetadata.Has(name) {
			return false, false
		}
		if name == "Entity" {
			found = true
		}
	}
	return found, true
}

// Collects the column decorators of one class. Returns false when a member is not a plain column property.
func collectMemberColumns(entity *ast.Node, typeChecker *checker.Checker, collection *columnCollection) bool {
	for _, member := range tsx.WithoutReparsed(entity.Members()) {
		if !ast.IsPropertyDeclaration(member) || !ast.IsIdentifier(member.Name()) || collection.properties.Has(member.Name().Text()) {
			return false
		}
		memberName := member.Name().Text()
		collection.properties.Add(memberName)
		for _, modifier := range member.Decorators() {
			expression := tsx.Unreparse(modifier.Expression())
			if !ast.IsCallExpression(expression) {
				return false
			}
			name := decoratorName(expression, typeChecker)
			if name == "Index" {
				continue
			}
			if !columnKinds.Has(name) || collection.columns.Has(memberName) {
				return false
			}
			info := columnInfo(expression)
			if info == nil {
				return false
			}
			collectSelectedColumn(info, collection.columns, memberName, collection.wide)
			if name == "PrimaryColumn" || name == "PrimaryGeneratedColumn" {
				collection.primary.Add(memberName)
			}
		}
	}
	return true
}

func entityColumns(entity *ast.Node, typeChecker *checker.Checker) *entityColumnsResult {
	collection := columnCollection{
		entityColumnsResult: entityColumnsResult{
			columns: jskit.NewSet[string](),
			wide:    jskit.NewSet[string](),
			primary: jskit.NewSet[string](),
		},
		properties: jskit.NewSet[string](),
	}
	visited := jskit.NewSet[*ast.Node]()
	isEntity := false
	for entity != nil && !visited.Has(entity) {
		if !ast.IsClassDeclaration(entity) || ast.GetSourceFileOfNode(entity).IsDeclarationFile {
			return nil
		}
		visited.Add(entity)
		declaresEntity, valid := hasEntityDecorator(entity, typeChecker)
		if !valid {
			return nil
		}
		if declaresEntity && visited.Len() == 1 {
			isEntity = true
		}
		if !collectMemberColumns(entity, typeChecker, &collection) {
			return nil
		}
		inherited := ast.GetHeritageClause(entity, ast.KindExtendsKeyword)
		if inherited == nil {
			if isEntity {
				return &collection.entityColumnsResult
			}
			return nil
		}
		bases := inherited.AsHeritageClause().Types.Nodes
		if len(bases) == 0 || !ast.IsIdentifier(tsx.Unreparse(bases[0].Expression())) {
			return nil
		}
		symbol := typeChecker.GetTypeAtLocation(bases[0]).Symbol()
		if symbol == nil {
			return nil
		}
		entity = symbol.ValueDeclaration
	}
	return nil
}

func collectSelectedColumn(info *columnInfoResult, columns *jskit.Set[string], memberName string, wide *jskit.Set[string]) {
	if info.selected {
		columns.Add(memberName)
		if info.wide {
			wide.Add(memberName)
		}
	}
}

func isColumnOptionsSelected(options *ast.Node, current bool) (bool, bool) {
	selected := current
	for _, property := range options.Properties() {
		if ast.IsShorthandPropertyAssignment(property) {
			if property.Name().Text() == "transformer" || property.Name().Text() == "select" {
				return false, false
			}
			continue
		}
		if !ast.IsPropertyAssignment(property) || !(ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name())) {
			return false, false
		}
		switch property.Name().Text() {
		case "transformer":
			return false, false
		case "select":
			selected = skipOuterExpressions(tsx.Unreparse(property.Initializer())).Kind == ast.KindTrueKeyword
		}
	}
	return selected, true
}

func isColumnSelected(call *ast.Node) bool {
	selected := true
	for _, rawArgument := range tsx.Arguments(call) {
		argument := tsx.Unreparse(rawArgument)
		if ast.IsStringLiteralLike(argument) {
			continue
		}
		if !ast.IsObjectLiteralExpression(argument) {
			return false
		}
		next, valid := isColumnOptionsSelected(argument, selected)
		if !valid {
			return false
		}
		selected = next
	}
	return selected
}

func hasAnyColumnDecorator(entity *ast.Node, typeChecker *checker.Checker) bool {
	for _, member := range tsx.WithoutReparsed(entity.Members()) {
		if !ast.IsPropertyDeclaration(member) {
			continue
		}
		for _, modifier := range member.Decorators() {
			expression := tsx.Unreparse(modifier.Expression())
			if ast.IsCallExpression(expression) && columnKinds.Has(decoratorName(expression, typeChecker)) {
				return true
			}
		}
	}
	return false
}

// TypeormReadableColumn is typeormReadableColumn: whether `field` on a TypeORM `@Entity()` class is a decorated column
// selected by default, or nil when `row` is not a TypeORM entity class.
func TypeormReadableColumn(row *checker.Type, field string, checker *checker.Checker) *bool {
	if row.Symbol() == nil {
		return nil
	}
	entity := row.Symbol().ValueDeclaration
	if entity == nil || !ast.IsClassDeclaration(entity) || ast.GetSourceFileOfNode(entity).IsDeclarationFile {
		return nil
	}
	if declared, _ := hasEntityDecorator(entity, checker); !declared && !hasAnyColumnDecorator(entity, checker) {
		return nil
	}
	selected := false
	symbol := checker.GetPropertyOfType(row, field)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return &selected
	}
	for _, declaration := range symbol.Declarations {
		if !ast.IsPropertyDeclaration(declaration) {
			continue
		}
		for _, modifier := range declaration.Decorators() {
			expression := tsx.Unreparse(modifier.Expression())
			if ast.IsCallExpression(expression) && columnKinds.Has(decoratorName(expression, checker)) {
				selected = isColumnSelected(expression)
				return &selected
			}
		}
	}
	return &selected
}

func mappedColumns(callback *ast.Node, typeChecker *checker.Checker) *mappedColumnsResult {
	if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 1 {
		return nil
	}
	if modifiers := callback.Modifiers(); modifiers != nil && len(tsx.WithoutReparsed(modifiers.Nodes)) != 0 {
		return nil
	}
	parameter := tsx.Parameters(callback)[0]
	if !ast.IsIdentifier(parameter.Name()) || tsx.DeclaredType(parameter) != nil || parameter.Initializer() != nil {
		return nil
	}
	body := tsx.Unreparse(callback.Body())
	for ast.IsParenthesizedExpression(body) {
		body = tsx.Unreparse(body.Expression())
	}
	if !ast.IsObjectLiteralExpression(body) || len(body.Properties()) == 0 {
		return nil
	}
	names := jskit.NewSet[string]()
	for _, property := range body.Properties() {
		if !ast.IsPropertyAssignment(property) || !(ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name())) {
			return nil
		}
		read := tsx.Unreparse(property.Initializer())
		if !ast.IsPropertyAccessExpression(read) {
			return nil
		}
		receiver := tsx.Unreparse(read.Expression())
		if !ast.IsIdentifier(receiver) || receiver.Text() != parameter.Name().Text() || read.QuestionDotToken() != nil || !ast.IsIdentifier(read.Name()) {
			return nil
		}
		readType := typeChecker.GetTypeAtLocation(read)
		variants := []*checker.Type{readType}
		if readType.IsUnion() && readType.Types() != nil {
			variants = readType.Types()
		}
		for _, variant := range variants {
			if variant.Flags()&scalarFlags == 0 {
				return nil
			}
		}
		names.Add(read.Name().Text())
	}
	symbol := typeChecker.GetTypeAtLocation(parameter.Name()).Symbol()
	if symbol == nil || symbol.ValueDeclaration == nil {
		return nil
	}
	return &mappedColumnsResult{entity: symbol.ValueDeclaration, names: names}
}

// ReturnedRowMap is returnedRowMap. The result is a CallExpression, nil where TypeScript returns undefined.
func ReturnedRowMap(awaited *ast.Node) *ast.Node {
	receiver := awaited
	for ast.IsParenthesizedExpression(tsx.Parent(receiver)) {
		receiver = tsx.Parent(receiver)
	}
	if declaration := tsx.Parent(receiver); ast.IsVariableDeclaration(declaration) {
		list := tsx.Parent(declaration)
		statement := tsx.Parent(list)
		if tsx.Unreparse(declaration.Initializer()) != receiver ||
			!ast.IsIdentifier(declaration.Name()) || tsx.DeclaredType(declaration) != nil ||
			!ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsConst == 0 ||
			len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
			!ast.IsVariableStatement(statement) || !ast.IsBlock(tsx.Parent(statement)) {
			return nil
		}
		block := tsx.Parent(statement)
		statements := tsx.Statements(block)
		// The local cannot escape if declaration and mapping return are the only statements in a function body.
		if len(statements) != 2 || statements[0] != statement || !ast.IsFunctionLike(tsx.Parent(block)) {
			return nil
		}
		returned := statements[1]
		if !ast.IsReturnStatement(returned) {
			return nil
		}
		expression := tsx.Unreparse(returned.Expression())
		if expression == nil || !ast.IsCallExpression(expression) {
			return nil
		}
		method := tsx.Unreparse(expression.Expression())
		if !ast.IsPropertyAccessExpression(method) {
			return nil
		}
		receiver = tsx.Unreparse(method.Expression())
		if !ast.IsIdentifier(receiver) || receiver.Text() != declaration.Name().Text() {
			return nil
		}
	}
	method := tsx.Parent(receiver)
	if !ast.IsPropertyAccessExpression(method) || tsx.Unreparse(method.Expression()) != receiver || method.Name().Text() != "map" {
		return nil
	}
	call := tsx.Parent(method)
	if ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == method && len(tsx.Arguments(call)) == 1 &&
		ast.IsReturnStatement(tsx.Parent(call)) {
		return call
	}
	return nil
}

// CheckTypeormProjection is checkTypeormProjection. call and rowMap are CallExpressions.
func CheckTypeormProjection(call *ast.Node, rowMap *ast.Node, context *rule.Context) {
	if !collections.IsStandardArrayCall(rowMap, context.Checker) {
		return
	}
	projection := mappedColumns(tsx.Unreparse(tsx.Arguments(rowMap)[0]), context.Checker)
	if projection == nil {
		return
	}
	metadata := entityColumns(projection.entity, context.Checker)
	if metadata == nil || metadata.primary.Len() == 0 {
		return
	}
	for _, name := range metadata.primary.Values() {
		if !projection.names.Has(name) {
			return
		}
	}
	for _, name := range projection.names.Values() {
		if !metadata.columns.Has(name) {
			return
		}
	}
	var unused []string
	for _, name := range metadata.wide.Values() {
		if !projection.names.Has(name) {
			unused = append(unused, name)
		}
	}
	if len(unused) == 0 {
		return
	}
	selection := make([]string, 0, projection.names.Len())
	for _, name := range projection.names.Values() {
		selection = append(selection, name+": true")
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return
	}
	context.Report(callee.Name(), "typeorm-wide-projection",
		"Consider select: { "+strings.Join(selection, ", ")+" } to avoid loading unused wide columns ("+
			strings.Join(unused, ", ")+"). Confirm that subscribers and loaders do not need the full entity.", "", nil)
}

// IsWhereOnlyOptions is isWhereOnlyOptions. call is a CallExpression.
func IsWhereOnlyOptions(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return true
	}
	options := tsx.Unreparse(arguments[0])
	if len(arguments) != 1 || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	for _, property := range options.Properties() {
		if !(ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) ||
			ast.IsComputedPropertyName(property.Name()) || property.Name().Text() != "where" {
			return false
		}
	}
	return true
}
