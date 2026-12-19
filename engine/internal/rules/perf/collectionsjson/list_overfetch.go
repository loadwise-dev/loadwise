// Port of lib/performance/collections/list-overfetch.ts.
// A list query with no projection that drags large columns or deeply nested relations along with
// every row.
package collectionsjson

import (
	"slices"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormprisma"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormtypeorm"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collectionslist"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const listOverfetchRuleID = "list-query-overfetch" // RULE_ID of list-overfetch.ts
const minNestedRelations = 2

var (
	prismaWideTypes       = map[string]bool{"Json": true, "Bytes": true}
	prismaWideNativeTypes = map[string]bool{"Text": true, "MediumText": true, "LongText": true, "Xml": true}
	smallJsonColumnName   = jsre.MustCompile(`^(?:meta|metadata|settings|tags|config|preferences)$`, "i")
	exportFunctionName    = jsre.MustCompile(`^export`, "i")
	rowCallbackMethods    = map[string]bool{"map": true, "filter": true, "forEach": true, "some": true, "every": true, "find": true, "flatMap": true}
)

const SMALL_JSON_REASON = "The column's name suggests a small JSON value, so it may not make the rows heavy."
const unfollowedRowsReason = "The rows are returned or passed on whole, so whether the large columns are used downstream could not be shown."
const noSchemaReason = "No schema was found for this model, so the loaded columns could not be checked."

// unreadColumns holds the large columns the code never reads, and whether the rows were followed far enough to say
// so.
type unreadColumns struct {
	columns  []*model.SchemaColumn
	followed bool
}

func objectArgument(call *ast.Node) *ast.Node {
	options := sharedmisc.UnwrapExpression(argumentAt(call, 0))
	if options != nil && ast.IsObjectLiteralExpression(options) {
		return options
	}
	return nil
}

// A missing or explicitly undefined argument cannot carry a projection.
func hasUnreadableOptions(call *ast.Node, options *ast.Node, typeChecker *checker.Checker) bool {
	if options != nil || len(tsx.Arguments(call)) == 0 {
		return false
	}
	return !coresyntaxast.IsUnshadowedGlobal(sharedmisc.UnwrapExpression(argumentAt(call, 0)), "undefined", typeChecker)
}

// IsSmallPage is isSmallPage.
func IsSmallPage(options *ast.Node) bool {
	take := perfanalysis.ObjectProperty(options, "take")
	if take == nil || !ast.IsNumericLiteral(take) {
		return false
	}
	rows, ok := jskit.ToNumber(take.Text())
	return ok && rows <= collectionslist.SMALL_PAGE_ROWS
}

func wideColumns(table *model.SchemaTable, isWide func(column *model.SchemaColumn) bool) []*model.SchemaColumn {
	columns := []*model.SchemaColumn{}
	for _, column := range table.Columns.Values() {
		if isWide(column) {
			columns = append(columns, column)
		}
	}
	return columns
}

// ColumnLabel is columnLabel.
func ColumnLabel(column *model.SchemaColumn) string {
	nativeOrType := column.NativeType
	if nativeOrType == "" {
		nativeOrType = column.Type
	}
	return column.Name + " (" + nativeOrType + ")"
}

// IsWidePrismaColumn is isWidePrismaColumn.
func IsWidePrismaColumn(column *model.SchemaColumn) bool {
	return prismaWideTypes[strings.Replace(column.Type, "[]", "", 1)] ||
		(column.Type == "String" && column.NativeType != "" && prismaWideNativeTypes[column.NativeType])
}

// LooksLikeSmallJson is looksLikeSmallJson: a Json[] list or a Json column named like a small blob is probably not
// what makes rows large.
func LooksLikeSmallJson(column *model.SchemaColumn) bool {
	return column.Type == "Json[]" || (column.Type == "Json" && smallJsonColumnName.Test(column.Name))
}

func isWideTypeormColumn(column *model.SchemaColumn) bool {
	return !column.Array && column.Type != "" && ormtypeorm.WideTypes.Has(jskit.ToLowerCase(column.Type))
}

// maxDepth is `Math.max(0, ...depths)`.
func maxDepth(depths []int) int {
	deepest := 0
	for _, depth := range depths {
		deepest = max(deepest, depth)
	}
	return deepest
}

// `include` inside `include`: how many relation levels one query loads.
func prismaIncludeDepth(options *ast.Node) int {
	include := perfanalysis.ObjectProperty(options, "include")
	if include == nil || !ast.IsObjectLiteralExpression(include) {
		return 0
	}
	nested := []int{}
	for _, property := range include.Properties() {
		depth := 0
		if ast.IsPropertyAssignment(property) {
			value := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
			if ast.IsObjectLiteralExpression(value) {
				depth = prismaIncludeDepth(value)
			}
		}
		nested = append(nested, depth)
	}
	return 1 + maxDepth(nested)
}

func relationObjectDepth(relations *ast.Node) int {
	nested := []int{}
	for _, property := range relations.Properties() {
		depth := 0
		if ast.IsPropertyAssignment(property) {
			value := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
			if ast.IsObjectLiteralExpression(value) {
				depth = relationObjectDepth(value)
			}
		}
		nested = append(nested, depth)
	}
	return 1 + maxDepth(nested)
}

// 'a.b' in the array form and `{ a: { b: true } }` in the object form both load two levels.
func typeormRelationDepth(options *ast.Node) int {
	relations := perfanalysis.ObjectProperty(options, "relations")
	if relations == nil {
		return 0
	}
	if ast.IsObjectLiteralExpression(relations) {
		return relationObjectDepth(relations)
	}
	if !ast.IsArrayLiteralExpression(relations) {
		return 0
	}
	depths := []int{}
	for _, element := range relations.Elements() {
		element = tsx.Unreparse(element)
		depth := 0
		if ast.IsStringLiteralLike(element) {
			// `element.text.split('.').length`
			depth = strings.Count(element.Text(), ".") + 1
		}
		depths = append(depths, depth)
	}
	return maxDepth(depths)
}

func bodyUsesOnlyFields(name *ast.Node, body *ast.Node, fields map[string]bool) bool {
	if ast.IsObjectBindingPattern(name) {
		for _, element := range name.Elements() {
			binding := element.AsBindingElement()
			field := binding.PropertyName
			if field == nil {
				field = binding.Name()
			}
			if binding.DotDotDotToken != nil || !ast.IsIdentifier(field) {
				return false
			}
			fields[field.Text()] = true
		}
		return true
	}
	if !ast.IsIdentifier(name) {
		return false
	}
	return !slices.ContainsFunc(IdentifierUses(body, name.Text(), name), func(use *ast.Node) bool {
		access := tsx.Parent(use)
		if !ast.IsPropertyAccessExpression(access) || tsx.Unreparse(access.Expression()) != use {
			return true
		}
		fields[access.Name().Text()] = true
		return false
	})
}

// IdentifierUses is identifierUses: every identifier spelled `name` under `root` except the declaration itself, by
// text and not by symbol.
func IdentifierUses(root *ast.Node, name string, declaration *ast.Node) []*ast.Node {
	uses := []*ast.Node{}
	identifiers, _ := sharedmisc.IdentifiersByName(root).Get(name)
	for _, use := range identifiers {
		if use != declaration {
			uses = append(uses, use)
		}
	}
	return uses
}

// How one use of the result list touches its rows: only counts and per-row field reads can be
// followed.
func followRowUse(use *ast.Node, fields map[string]bool) bool {
	parent := tsx.Parent(use)
	if ast.IsForOfStatement(parent) && tsx.Unreparse(parent.AsForInOrOfStatement().Expression) == use {
		initializer := parent.AsForInOrOfStatement().Initializer
		if !ast.IsVariableDeclarationList(initializer) {
			return false
		}
		declarations := initializer.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 0 {
			return false
		}
		return bodyUsesOnlyFields(declarations[0].Name(), parent.AsForInOrOfStatement().Statement, fields)
	}
	if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != use {
		return false
	}
	if parent.Name().Text() == "length" {
		return true
	}
	call := tsx.Parent(parent)
	var callback *ast.Node
	if ast.IsCallExpression(call) && tsx.Unreparse(call.Expression()) == parent {
		callback = sharedmisc.UnwrapExpression(argumentAt(call, 0))
	}
	if callback == nil || !rowCallbackMethods[parent.Name().Text()] || !coresyntaxast.HasFunctionBody(callback) {
		return false
	}
	parameters := tsx.Parameters(callback)
	return len(parameters) == 0 || bodyUsesOnlyFields(parameters[0].Name(), callback.Body(), fields)
}

// fieldsRead is the row fields read from the awaited result, or nil when the rows are used in a way that cannot be
// followed.
func fieldsRead(call *ast.Node) map[string]bool {
	awaited := queryloopsquery.AwaitedResult(call)
	var declaration *ast.Node
	if awaited != nil && !ast.IsParenthesizedExpression(tsx.Parent(awaited)) {
		declaration = tsx.Parent(awaited)
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	functionWithBody := tsx.FindAncestor(call, coresyntaxast.HasFunctionBody)
	if functionWithBody == nil {
		return nil
	}
	scope := functionWithBody.Body()
	fields := map[string]bool{}
	for _, use := range IdentifierUses(scope, declaration.Name().Text(), declaration.Name()) {
		if !followRowUse(use, fields) {
			return nil
		}
	}
	return fields
}

// Large columns the code provably never reads, and whether the rows were followed far enough to say
// so.
func unreadWide(call *ast.Node, wide []*model.SchemaColumn) unreadColumns {
	read := fieldsRead(call)
	if read == nil {
		return unreadColumns{columns: wide}
	}
	unread := []*model.SchemaColumn{}
	for _, column := range wide {
		if !read[column.Name] {
			unread = append(unread, column)
		}
	}
	return unreadColumns{columns: unread, followed: true}
}

func describe(wide []*model.SchemaColumn, depth int, relationNoun string) string {
	parts := []string{}
	if len(wide) > 0 {
		labels := make([]string, 0, len(wide))
		for _, column := range wide {
			labels = append(labels, ColumnLabel(column))
		}
		parts = append(parts, "loads large columns for every row ("+strings.Join(labels, ", ")+")")
	}
	if depth >= minNestedRelations {
		parts = append(parts, relationNoun+" "+strconv.Itoa(depth)+" relation levels deep")
	}
	return strings.Join(parts, " and ")
}

func report(context *rule.Context, node *ast.Node, label string, problem string, contextualReason string) {
	context.Report(
		node,
		listOverfetchRuleID,
		label+" has no projection and "+problem+". Select only the fields the list needs (`select`, or `omit` for the large ones) and load details when one row is opened. Ignore if every field is shown.",
		contextualReason,
		nil,
	)
}

func prismaContextualReason(table *model.SchemaTable, wide []*model.SchemaColumn, depth int, onlyUnfollowedColumns bool) string {
	if table == nil {
		return noSchemaReason
	}
	if onlyUnfollowedColumns {
		return unfollowedRowsReason
	}
	onlySmallJson := len(wide) > 0 && depth < minNestedRelations && !slices.ContainsFunc(wide, func(column *model.SchemaColumn) bool {
		return !LooksLikeSmallJson(column)
	})
	if onlySmallJson {
		return SMALL_JSON_REASON
	}
	return ""
}

func isExportFunction(call *ast.Node) bool {
	function := tsx.FindAncestor(call, coresyntaxast.HasFunctionBody)
	name := ""
	if function != nil && function.Name() != nil && ast.IsIdentifier(function.Name()) {
		name = function.Name().Text()
	}
	return exportFunctionName.Test(name)
}

func checkPrisma(call *ast.Node, access *ast.Node, context *rule.Context) {
	if access.Name().Text() != "findMany" || !prismaModelOf(access.Name(), context) {
		return
	}
	options := objectArgument(call)
	if hasUnreadableOptions(call, options, context.Checker) ||
		perfanalysis.ObjectProperty(options, "select") != nil ||
		perfanalysis.ObjectProperty(options, "omit") != nil {
		return
	}
	var table *model.SchemaTable
	if site := ormprisma.QuerySite(context.FS(), call, context.Checker); site != nil {
		table = site.Table
	}
	found := []*model.SchemaColumn{}
	if table != nil && !IsSmallPage(options) {
		found = wideColumns(table, IsWidePrismaColumn)
	}
	unread := unreadWide(call, found)
	wide := unread.columns
	depth := prismaIncludeDepth(options)
	if len(wide) == 0 && depth < minNestedRelations {
		return
	}
	onlyUnfollowedColumns := !unread.followed && depth < minNestedRelations
	var reason string
	if isExportFunction(call) {
		reason = "Runs in an export function that may intentionally load full columns."
	} else {
		reason = prismaContextualReason(table, wide, depth, onlyUnfollowedColumns)
	}
	report(context, access.Name(), "findMany()", describe(wide, depth, "includes"), reason)
}

func checkTypeorm(call *ast.Node, access *ast.Node, context *rule.Context) {
	if access.Name().Text() != "find" || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"typeorm"}) {
		return
	}
	options := objectArgument(call)
	if hasUnreadableOptions(call, options, context.Checker) || perfanalysis.ObjectProperty(options, "select") != nil {
		return
	}
	awaited := queryloopsquery.AwaitedResult(call)
	if awaited != nil && ormtypeorm.ReturnedRowMap(awaited) != nil {
		return
	}
	var table *model.SchemaTable
	if site := ormprisma.QuerySite(context.FS(), call, context.Checker); site != nil {
		table = site.Table
	}
	if table == nil {
		return
	}
	found := []*model.SchemaColumn{}
	if !IsSmallPage(options) {
		found = wideColumns(table, isWideTypeormColumn)
	}
	unread := unreadWide(call, found)
	wide := unread.columns
	depth := typeormRelationDepth(options)
	if len(wide) == 0 && depth < minNestedRelations {
		return
	}
	onlyUnfollowedColumns := !unread.followed && depth < minNestedRelations
	reason := ""
	if onlyUnfollowedColumns {
		reason = unfollowedRowsReason
	}
	report(context, access.Name(), "find()", describe(wide, depth, "loads"), reason)
}

// Drizzle and MikroORM reads found by their own files; only columns the code may read are reported.
func reportWideList(list *collectionslist.WideList, context *rule.Context) {
	if list == nil {
		return
	}
	columns := make([]*model.SchemaColumn, 0, len(list.Columns))
	for index := range list.Columns {
		columns = append(columns, &list.Columns[index])
	}
	unread := unreadWide(list.Query, columns)
	if len(unread.columns) == 0 {
		return
	}
	reason := unfollowedRowsReason
	if unread.followed {
		reason = ""
	}
	context.Report(
		list.Node,
		listOverfetchRuleID,
		list.Label+" has no projection and "+describe(unread.columns, 0, "loads")+". "+list.Fix+", and load details when one row is opened. Ignore if every field is shown.",
		reason,
		nil,
	)
}

// ListOverfetchCheck is check of list-overfetch.ts.
func ListOverfetchCheck(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) {
		return
	}
	checkPrisma(call, access, context)
	checkTypeorm(call, access, context)
	checkSequelize(call, access, context)
	checkMongoose(call, access, context)
	reportWideList(collectionslist.DrizzleWideList(call, access, context.Checker), context)
	reportWideList(collectionslist.MikroOrmWideList(call, access, context.Checker), context)
}
