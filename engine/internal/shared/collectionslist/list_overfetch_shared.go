// Port of lib/performance/collections/list-overfetch-shared.ts.
// What the Drizzle and MikroORM checks of list-query-overfetch share.
package collectionslist

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schema"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// WideList is a list read with no projection: the call that runs it, where to report, and the large columns it
// loads for every row.
type WideList struct {
	Query   *ast.Node
	Node    *ast.Node
	Label   string
	Columns []model.SchemaColumn
	Fix     string
}

// SMALL_PAGE_ROWS: a small page of wide rows is cheap enough that the projection advice is not worth the noise. Every
// ORM check of list-query-overfetch uses this threshold.
const SMALL_PAGE_ROWS = 100

// skipOuterExpressions is `ts.skipOuterExpressions(node)` for an expression that may be undefined (nil stays nil).
func skipOuterExpressions(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

// isQuietLimit: a limit that is set but not a literal above the threshold: a small page, or one whose size is
// unknown, so precision wins.
func isQuietLimit(limit *ast.Node) bool {
	if limit == nil {
		return false
	}
	value := skipOuterExpressions(limit)
	if !ast.IsNumericLiteral(value) {
		return true
	}
	number, ok := jskit.ToNumber(value.Text())
	return ok && number <= SMALL_PAGE_ROWS
}

// readsOneRow: `const [row] = await query` or `(await query)[0]` reads one row, so it is not a list.
func readsOneRow(query *ast.Node) bool {
	awaited := queryloopsquery.AwaitedResult(query)
	if awaited == nil {
		return false
	}
	declaration := tsx.Parent(awaited)
	if ast.IsVariableDeclaration(declaration) && ast.IsArrayBindingPattern(declaration.Name()) {
		return true
	}
	return queryloopsquery.FirstElementRead(awaited) != nil
}

// optionValue is an option's value: the initializer, or the name of a shorthand `{ limit }`. nil when undefined.
func optionValue(options *ast.Node, name string) *ast.Node {
	for _, property := range options.Properties() {
		if propertyName, ok := perfanalysis.PropertyName(property); !ok || propertyName != name {
			continue
		}
		if ast.IsShorthandPropertyAssignment(property) {
			return property.Name()
		}
		if ast.IsPropertyAssignment(property) {
			return skipOuterExpressions(tsx.Unreparse(property.Initializer()))
		}
	}
	return nil
}

func wideColumn(name string, columnType string) model.SchemaColumn {
	return *schema.CreateColumn(schema.ColumnInit{Name: name, Type: columnType})
}

// declaredInPackage is `declaredInPackage(node, checker, packages)` of ts-helpers.ts. The file system of its package
// probes is the job's, found through the checker (the TypeScript version receives only the checker).
func declaredInPackage(node *ast.Node, typeChecker *checker.Checker, packages []string) bool {
	return perfanalysis.DeclaredInPackage(rule.ProgramOfChecker(typeChecker).FS, node, typeChecker, packages)
}
