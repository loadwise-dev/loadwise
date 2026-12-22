// Port of lib/performance/orm/prisma-wide-projection.ts.
// A Prisma read without a projection whose local result is only read through fields that leave the
// model's large columns untouched.
package frontendfrontend2

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/collectionsjson"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormprisma"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/exposuremass"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const wideProjectionRuleID = "prisma-wide-projection"
const listRuleID = "list-query-overfetch"
const listRead = "findMany"

// prismaWideProjectionReadMethods is READ_METHODS of prisma-wide-projection.ts (memory-growth.ts has its own).
var prismaWideProjectionReadMethods = jskit.NewSet("findUnique", "findUniqueOrThrow", "findFirst", "findFirstOrThrow", listRead)

// Additional providers where this rule can inspect Json and Bytes columns directly.
var extraProjectionProviders = map[string]bool{"sqlite": true, "mongodb": true}

const takeKey = "take"

const clientClass = "PrismaClient"
const omitKey = "omit"

var clientOmitByProgram = rule.NewKey[bool]("frontendfrontend2.prisma-wide-projection.client-omit")

var nodeModulesSegment = jsre.MustCompile(`[\\/]node_modules[\\/]`, "")
var nodeModulesSegmentAnyCase = jsre.MustCompile(`[\\/]node_modules[\\/]`, "i")

// readOptions are the query options this rule can read: the columns `omit` drops and the literal itself.
type readOptions struct {
	// options is nil where the TS leaves it undefined.
	options *ast.Node
	omitted *jskit.Set[string]
}

// literalKey is the key of a name node written as an identifier or a string literal; "" is the TS undefined.
func literalKey(name *ast.Node) string {
	if ast.IsIdentifier(name) || ast.IsStringLiteral(name) {
		return name.Text()
	}
	return ""
}

// `omit: { body: true }` as written, or nil when any entry is not a literal `true` or `false`.
func omittedColumns(omit *ast.Node) *jskit.Set[string] {
	if !ast.IsObjectLiteralExpression(omit) {
		return nil
	}
	names := jskit.NewSet[string]()
	for _, property := range omit.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return nil
		}
		name := literalKey(property.Name())
		value := sharedmisc.UnwrapExpression(property.Initializer()).Kind
		if name == "" || (value != ast.KindTrueKeyword && value != ast.KindFalseKeyword) {
			return nil
		}
		if value == ast.KindTrueKeyword {
			names.Add(name)
		}
	}
	return names
}

// Nil when the options cannot be read, select a projection or include relations.
func prismaReadOptions(call *ast.Node) *readOptions {
	if len(tsx.Arguments(call)) > 1 {
		return nil
	}
	options := sharedmisc.UnwrapExpression(astkit.RawArgument(call, 0))
	if options == nil {
		return &readOptions{omitted: jskit.NewSet[string]()}
	}
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		name := literalKey(property.Name())
		if name == "" || name == "select" || name == "include" {
			return nil
		}
		if name == "omit" && !ast.IsPropertyAssignment(property) {
			return nil
		}
	}
	omit := perfanalysis.ObjectProperty(options, "omit")
	omitted := jskit.NewSet[string]()
	if omit != nil {
		omitted = omittedColumns(omit)
	}
	if omitted == nil {
		return nil
	}
	return &readOptions{options: options, omitted: omitted}
}

// The array parameter, a function's `arguments` or a `thisArg` would hand whole rows on, so only a
// one-parameter arrow, or a function expression that does neither, is followed.
func isFollowedMapCallback(call *ast.Node, callback *ast.Node) bool {
	if callback == nil || !(ast.IsArrowFunction(callback) || ast.IsFunctionExpression(callback)) {
		return false
	}
	if len(tsx.Parameters(callback)) != 1 {
		return false
	}
	return ast.IsArrowFunction(callback) || (len(tsx.Arguments(call)) == 1 && !exposuremass.ReadsArguments(callback.Body()))
}

// Only `.length`, `for…of` and `map` keep every row local; `filter` or `find` hand rows on whole.
func followListUse(use *ast.Node, fields *jskit.Set[string], typeChecker *checker.Checker) bool {
	parent := tsx.Parent(use)
	if ast.IsForOfStatement(parent) && tsx.Unreparse(parent.Expression()) == use {
		list := parent.Initializer()
		// A `var` row outlives the loop, so reads after it would not be followed.
		if !ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsBlockScoped == 0 {
			return false
		}
		declarations := list.AsVariableDeclarationList().Declarations.Nodes
		if len(declarations) == 0 {
			return false
		}
		return exposuremass.RowFieldsRead(declarations[0].Name(), parent.Statement(), fields, typeChecker)
	}
	if !ast.IsPropertyAccessExpression(parent) || tsx.Unreparse(parent.Expression()) != use {
		return false
	}
	if parent.Name().Text() == "length" {
		return true
	}
	call := tsx.Parent(parent)
	if parent.Name().Text() != "map" || !ast.IsCallExpression(call) || tsx.Unreparse(call.Expression()) != parent {
		return false
	}
	callback := sharedmisc.UnwrapExpression(astkit.RawArgument(call, 0))
	if !isFollowedMapCallback(call, callback) {
		return false
	}
	row := tsx.Parameters(callback)[0]
	return exposuremass.RowFieldsRead(row.Name(), callback.Body(), fields, typeChecker)
}

// The fields read from a `const` result, or nil when the result is used in a way that cannot
// be followed.
func fieldsRead(call *ast.Node, isList bool, typeChecker *checker.Checker) *jskit.Set[string] {
	awaited := queryloopsquery.AwaitedResult(call)
	if awaited == nil {
		return nil
	}
	declaration := tsx.Parent(awaited)
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != awaited {
		return nil
	}
	list := tsx.Parent(declaration)
	if !ast.IsIdentifier(declaration.Name()) || !ast.IsVariableDeclarationList(list) || list.Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	enclosing := tsx.FindAncestor(call, coresyntaxast.HasFunctionBody)
	if enclosing == nil {
		return nil
	}
	scope := enclosing.Body()
	if scope == nil {
		return nil
	}
	fields := jskit.NewSet[string]()
	// A delegate such as `prisma.user` shares the result's name, so only references to its symbol count.
	uses, ok := exposuremass.BindingReferences(declaration.Name(), scope, typeChecker)
	if !ok {
		return nil
	}
	for _, use := range uses {
		followed := false
		if isList {
			followed = followListUse(use, fields, typeChecker)
		} else {
			followed = exposuremass.FollowRowReference(use, fields)
		}
		if !followed {
			return nil
		}
	}
	return fields
}

// Options that set `omit`, or spread in options that might carry one when spreads count.
func mayCarryOmit(options *ast.Node, spreadCounts bool) bool {
	if options == nil || !ast.IsObjectLiteralExpression(options) {
		return false
	}
	return slices.ContainsFunc(options.Properties(), func(property *ast.Node) bool {
		if ast.IsSpreadAssignment(property) {
			return spreadCounts
		}
		return property.Name() != nil && literalKey(property.Name()) == omitKey
	})
}

func namesClientClass(construction *ast.Node) bool {
	callee := sharedmisc.UnwrapExpression(construction.Expression())
	name := ""
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name().Text()
	} else if ast.IsIdentifier(callee) {
		name = callee.Text()
	}
	return name == clientClass
}

// Options held in a variable count through its object literal initializer; any other value may carry
// an omit, so a constructor named PrismaClient that receives it is assumed to.
func variableMayCarryOmit(construction *ast.Node, argument *ast.Node, spreadCounts bool, typeChecker *checker.Checker) bool {
	var declaration *ast.Node
	if symbol := typeChecker.GetSymbolAtLocation(argument); symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	var initializer *ast.Node
	if declaration != nil && ast.IsVariableDeclaration(declaration) {
		initializer = sharedmisc.UnwrapExpression(declaration.Initializer())
	}
	if initializer != nil && ast.IsObjectLiteralExpression(initializer) {
		return mayCarryOmit(initializer, spreadCounts)
	}
	return namesClientClass(construction)
}

// Any `new Client({ omit })` or `super({ omit })`, whatever the class is called, since an aliased
// import, a re-export or a subclass would hide the PrismaClient name.
func constructsClientWithOmit(node *ast.Node, spreadCounts bool, typeChecker *checker.Checker) bool {
	if ast.IsNewExpression(node) || (ast.IsCallExpression(node) && tsx.Unreparse(node.Expression()).Kind == ast.KindSuperKeyword) {
		argument := sharedmisc.UnwrapExpression(astkit.RawArgument(node, 0))
		if mayCarryOmit(argument, spreadCounts) {
			return true
		}
		if argument != nil && ast.IsIdentifier(argument) && variableMayCarryOmit(node, argument, spreadCounts, typeChecker) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return constructsClientWithOmit(child, spreadCounts, typeChecker)
	})
}

// A client-level omit already drops columns from every read, and which client a call uses is not
// tracked across files, so any such client in the project keeps the rule quiet. Spread options count
// only in files that name PrismaClient.
func projectSetsClientOmit(context *rule.Context) bool {
	return clientOmitByProgram.InProgram(context.Program, func() bool {
		// getToolingSourceFiles of the native adapter: the source inputs outside node_modules.
		for _, source := range context.Program.TS.SourceFiles() {
			if !coresyntaxast.IsSourceInput(source.FileName()) || nodeModulesSegmentAnyCase.Test(source.FileName()) {
				continue
			}
			if source.IsDeclarationFile || nodeModulesSegment.Test(source.FileName()) {
				continue
			}
			namesClient := strings.Contains(source.Text(), clientClass)
			if (namesClient || strings.Contains(source.Text(), omitKey)) &&
				constructsClientWithOmit(source.AsNode(), namesClient, context.Checker) {
				return true
			}
		}
		return false
	})
}

// list-query-overfetch reports a findMany with inline options, no `omit` and a large page itself, unless
// it is turned off for the file.
func leftToListRule(method string, options *ast.Node, context *rule.Context) bool {
	return method == listRead &&
		options != nil &&
		perfanalysis.ObjectProperty(options, omitKey) == nil &&
		!collectionsjson.IsSmallPage(options) &&
		context.Scan.Policy.PerformanceRuleEnabled(listRuleID, context.FileName())
}

// `take: 0` loads no rows at all.
func takesNoRows(options *ast.Node) bool {
	if options == nil {
		return false
	}
	take := perfanalysis.ObjectProperty(options, takeKey)
	if take == nil || !ast.IsNumericLiteral(take) {
		return false
	}
	rows, ok := jskit.ToNumber(take.Text())
	return ok && rows == 0
}

// PrismaWideProjectionCheck is check of prisma-wide-projection.ts.
func PrismaWideProjectionCheck(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || !prismaWideProjectionReadMethods.Has(access.Name().Text()) {
		return
	}
	method := access.Name().Text()
	read := prismaReadOptions(call)
	if read == nil || takesNoRows(read.options) {
		return
	}
	table := ormprisma.PrismaTableFor(context.FS(), access, context.Checker, extraProjectionProviders)
	if table == nil || (ormprisma.SupportsPrismaQueries(table) && leftToListRule(method, read.options, context)) {
		return
	}
	if projectSetsClientOmit(context) {
		return
	}
	loaded := []*model.SchemaColumn{}
	for _, column := range table.Columns.Values() {
		if collectionsjson.IsWidePrismaColumn(column) && !read.omitted.Has(column.Name) {
			loaded = append(loaded, column)
		}
	}
	if len(loaded) == 0 {
		return
	}
	fields := fieldsRead(call, method == listRead, context.Checker)
	if fields == nil || fields.Len() == 0 {
		return
	}
	fieldNames := fields.Values()
	if slices.ContainsFunc(fieldNames, func(field string) bool { return !table.Columns.Has(field) }) {
		return
	}
	unused := []*model.SchemaColumn{}
	for _, column := range loaded {
		if !fields.Has(column.Name) {
			unused = append(unused, column)
		}
	}
	if len(unused) == 0 {
		return
	}
	selections := make([]string, 0, len(fieldNames))
	for _, field := range fieldNames {
		selections = append(selections, field+": true")
	}
	omissions := make([]string, 0, len(unused))
	labels := make([]string, 0, len(unused))
	for _, column := range unused {
		omissions = append(omissions, column.Name+": true")
		labels = append(labels, collectionsjson.ColumnLabel(column))
	}
	reason := ""
	if slices.IndexFunc(unused, func(column *model.SchemaColumn) bool { return !collectionsjson.LooksLikeSmallJson(column) }) == -1 {
		reason = collectionsjson.SMALL_JSON_REASON
	}
	context.Report(
		access.Name(),
		wideProjectionRuleID,
		method+"() loads large columns the code never reads ("+strings.Join(labels, ", ")+"). Use select: { "+strings.Join(selections, ", ")+" } for the fields it reads, or omit: { "+strings.Join(omissions, ", ")+" }.",
		reason,
		nil,
	)
}
