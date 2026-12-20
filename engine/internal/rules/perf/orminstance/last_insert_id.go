// Port of lib/performance/orm/last-insert-id.ts.
package orminstance

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// A single-row insert followed by `select last_insert_id()` in the same block.
type insertedIdSite struct {
	query       *ast.Node
	alias       string
	declaration *ast.Node
	statement   *ast.Node
	insert      *ast.Node
	receiver    *ast.Node
	table       *ast.Node
	row         *ast.Node
	next        *ast.Node
}

var idQuery = jsre.MustCompile(`^\s*select\s+last_insert_id\s*\(\s*\)\s+(?:as\s+)?([A-Za-z_]\w*)\s*(?:;\s*)?$`, "i")

func method(call *ast.Node, name string) *ast.Node {
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	callee := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == name && !ast.IsOptionalChain(call) {
		return tsx.Unreparse(callee.Expression())
	}
	return nil
}

func constDeclaration(statement *ast.Node) *ast.Node {
	if statement == nil || !ast.IsVariableStatement(statement) {
		return nil
	}
	list := statement.AsVariableStatement().DeclarationList
	declarations := list.AsVariableDeclarationList().Declarations.Nodes
	if list.Flags&ast.NodeFlagsConst != 0 && len(declarations) == 1 {
		return declarations[0]
	}
	return nil
}

func insertedIdQuery(call *ast.Node) *insertedIdSite {
	receiver := method(call, "execute")
	if receiver == nil || !ast.IsIdentifier(receiver) || len(tsx.Arguments(call)) != 1 {
		return nil
	}
	query := tsx.Unreparse(tsx.Arguments(call)[0])
	if !ast.IsTaggedTemplateExpression(query) || !ast.IsNoSubstitutionTemplateLiteral(query.AsTaggedTemplateExpression().Template) {
		return nil
	}
	match := idQuery.Exec(query.AsTaggedTemplateExpression().Template.Text())
	awaited := tsx.Parent(call)
	if match == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	declaration := tsx.Parent(awaited)
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	statement := tsx.Parent(tsx.Parent(declaration))
	if constDeclaration(statement) != declaration || !ast.IsBlock(tsx.Parent(statement)) {
		return nil
	}
	siblings := tsx.Statements(tsx.Parent(statement))
	index := slices.Index(siblings, statement)
	if index < 1 {
		return nil
	}
	insert := siblings[index-1]
	if !ast.IsExpressionStatement(insert) || !ast.IsAwaitExpression(tsx.Unreparse(insert.Expression())) {
		return nil
	}
	values := tsx.Unreparse(tsx.Unreparse(insert.Expression()).Expression())
	builder := method(values, "values")
	insertReceiver := method(builder, "insert")
	if insertReceiver == nil || !ast.IsIdentifier(insertReceiver) || insertReceiver.Text() != receiver.Text() ||
		len(tsx.Arguments(builder)) != 1 || len(tsx.Arguments(values)) != 1 {
		return nil
	}
	row := tsx.Unreparse(tsx.Arguments(values)[0])
	if !ast.IsObjectLiteralExpression(row) {
		return nil
	}
	site := &insertedIdSite{
		query: query, alias: match.Groups[1], declaration: declaration, statement: statement,
		insert: insert, receiver: receiver, table: tsx.Unreparse(tsx.Arguments(builder)[0]), row: row,
	}
	if index+1 < len(siblings) {
		site.next = siblings[index+1]
	}
	return site
}

// A connection's old LAST_INSERT_ID can survive an insert with an explicit key or no auto-increment
// column.
func hasGeneratedIntegerKey(site *insertedIdSite, context *rule.Context) bool {
	typeChecker := context.Checker
	table := perfanalysis.InitializerOf(site.table, typeChecker)
	if table == nil || !ast.IsCallExpression(table) {
		return false
	}
	callee := tsx.Unreparse(table.Expression())
	symbol := perfanalysis.ResolvedSymbol(callee, typeChecker)
	if symbol == nil || symbol.Name != "mysqlTable" || !perfanalysis.DeclaredInPackage(context.FS(), callee, typeChecker, []string{"drizzle-orm"}) {
		return false
	}
	arguments := tsx.Arguments(table)
	if len(arguments) < 2 {
		return false
	}
	columns := tsx.Unreparse(arguments[1])
	if !ast.IsObjectLiteralExpression(columns) {
		return false
	}
	var keys []string
	for _, column := range columns.Properties() {
		if !ast.IsPropertyAssignment(column) {
			return false
		}
		key, _ := perfanalysis.PropertyName(column)
		if key == "" {
			return false
		}
		expression := tsx.Unreparse(column.Initializer())
		generated := false
		for ast.IsCallExpression(expression) && ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) {
			access := tsx.Unreparse(expression.Expression())
			if access.Name().Text() == "autoincrement" {
				generated = true
			}
			expression = tsx.Unreparse(access.Expression())
		}
		if generated && ast.IsCallExpression(expression) {
			constructor := tsx.Unreparse(expression.Expression())
			integer := perfanalysis.ResolvedSymbol(constructor, typeChecker)
			if integer != nil && integer.Name == "int" && perfanalysis.DeclaredInPackage(context.FS(), constructor, typeChecker, []string{"drizzle-orm"}) {
				keys = append(keys, key)
			}
		}
	}
	if len(keys) != 1 {
		return false
	}
	for _, property := range site.row.Properties() {
		name, _ := perfanalysis.PropertyName(property)
		if name == "" || name == keys[0] {
			return false
		}
	}
	return true
}

const lastInsertIDRule = "drizzle-last-insert-id"

// CheckLastInsertId is checkLastInsertId (drizzle-last-insert-id).
func CheckLastInsertId(call *ast.Node, context *rule.Context) {
	site := insertedIdQuery(call)
	callee := tsx.Unreparse(call.Expression())
	if site == nil || !ast.IsPropertyAccessExpression(callee) {
		return
	}
	receiver := context.Checker.GetTypeAtLocation(site.receiver)
	types := []*checker.Type{receiver}
	if receiver.Flags()&checker.TypeFlagsIntersection != 0 && receiver.Types() != nil {
		types = receiver.Types()
	}
	mysqlDatabaseTypes := []string{"MySql2Database", "MySql2Transaction"}
	if !slices.ContainsFunc(types, func(candidate *checker.Type) bool {
		return perfanalysis.TypeFromPackage(candidate, []string{"drizzle-orm/mysql2"}, mysqlDatabaseTypes)
	}) {
		return
	}
	tag := tsx.Unreparse(site.query.AsTaggedTemplateExpression().Tag)
	sql := perfanalysis.ResolvedSymbol(tag, context.Checker)
	if sql == nil || sql.Name != "sql" || !perfanalysis.DeclaredInPackage(context.FS(), tag, context.Checker, []string{"drizzle-orm"}) ||
		!hasGeneratedIntegerKey(site, context) {
		return
	}
	context.Report(callee.Name(), lastInsertIDRule,
		"A single-row MySQL insert is followed by SELECT LAST_INSERT_ID(). Read the generated ID from the mysql2 insert result to avoid a second query and a connection-local lookup.", "", nil)
}
