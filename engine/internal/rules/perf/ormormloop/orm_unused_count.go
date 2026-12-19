// Port of lib/performance/orm/orm-unused-count.ts.
package ormormloop

// orm-unused-count: the Sequelize, MikroORM and Objection counterparts of typeorm-unused-count. A
// rows-plus-total call runs a second COUNT query, but the awaited destructuring keeps only the rows.

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/ormresolverslibrary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const ormUnusedCountRuleID = "orm-unused-count"

var objectionPackages = []string{"objection"}

// rowsSlot is `number | string`: a tuple index for `[rows, total]`, a property name for `{ rows, count }`-style
// objects.
type rowsSlot struct {
	isIndex  bool
	index    int
	property string
}

// countingMethod is CountingMethod: where a library puts the rows in its rows-plus-total result, and what to call
// instead.
type countingMethod struct {
	library     string
	packages    []string
	rowsSlot    rowsSlot
	replacement string
}

var countingMethods = map[string]countingMethod{
	"findAndCountAll": {
		library: "Sequelize", packages: ormresolverslibrary.SEQUELIZE_PACKAGES,
		rowsSlot: rowsSlot{property: "rows"}, replacement: "`findAll`",
	},
	"findAndCount": {
		library: "MikroORM", packages: ormresolverslibrary.MIKRO_ORM_PACKAGES,
		rowsSlot: rowsSlot{isIndex: true, index: 0}, replacement: "`find`",
	},
	"page": {
		library: "Objection", packages: objectionPackages,
		rowsSlot: rowsSlot{property: "results"}, replacement: "`.limit(pageSize).offset(page * pageSize)`",
	},
	"range": {
		library: "Objection", packages: objectionPackages,
		rowsSlot: rowsSlot{property: "results"}, replacement: "`.limit()` and `.offset()`",
	},
}

// True when the pattern names only the rows: `[rows]`, `[rows, ,]` or `{ rows }`, never a rest
// element or a default that could hide a later use of the total.
func keepsOnlyRows(name *ast.Node, slot rowsSlot) bool {
	if ast.IsArrayBindingPattern(name) {
		if !slot.isIndex {
			return false
		}
		// Array binding holes are nameless binding elements in typescript-go; TypeScript has an omitted
		// expression there, which `isBindingElement` rejects.
		var named []*ast.Node
		elements := name.Elements()
		for _, element := range elements {
			if ast.IsBindingElement(element) && element.Name() != nil {
				named = append(named, element)
			}
		}
		if len(named) != 1 || slot.index >= len(elements) {
			return false
		}
		rows := elements[slot.index]
		return named[0] == rows && rows.AsBindingElement().DotDotDotToken == nil
	}
	if !ast.IsObjectBindingPattern(name) || slot.isIndex {
		return false
	}
	elements := name.Elements()
	if len(elements) == 0 || len(elements) > 1 {
		return false
	}
	rows := elements[0]
	if rows.AsBindingElement().DotDotDotToken != nil {
		return false
	}
	key := rows.PropertyName()
	if key == nil {
		key = rows.Name()
	}
	return ast.IsIdentifier(key) && key.Text() == slot.property
}

func Check(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || ast.IsOptionalChain(call) {
		return
	}
	method, found := countingMethods[access.Name().Text()]
	if !found {
		return
	}
	awaited := queryloopsquery.AwaitedResult(call)
	if awaited == nil {
		return
	}
	initializer := sharedmisc.OutermostExpression(awaited)
	binding := tsx.Parent(initializer)
	if !ast.IsVariableDeclaration(binding) || tsx.Unreparse(binding.Initializer()) != initializer {
		return
	}
	if !keepsOnlyRows(binding.Name(), method.rowsSlot) {
		return
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), access.Name(), context.Checker, method.packages) {
		return
	}
	context.Report(
		access.Name(),
		ormUnusedCountRuleID,
		method.library+" `"+access.Name().Text()+"` runs a second query for the total, but this destructuring only keeps the rows. Use "+method.replacement+" with the same filter and paging to skip the count.",
		"", nil,
	)
}
