// Port of lib/performance/collections/list-overfetch-sequelize.ts.
// list-query-overfetch for Sequelize: `findAll` / `findAndCountAll` without `attributes` on a model
// with JSON, BLOB or TEXT columns.
package collectionsjson

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collectionslist"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/ormresolverslibrary"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/schemadrizzle"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const listOverfetchSequelizeRuleID = "list-query-overfetch" // RULE_ID of list-overfetch-sequelize.ts

var (
	sequelizeListMethods = map[string]bool{"findAll": true, "findAndCountAll": true}
	sequelizeWideTypes   = map[string]bool{"json": true, "jsonb": true, "blob": true, "text": true}
)

// `attributes: { exclude: ['body'] }` -> the excluded names, or nil for any other shape, which
// is a projection or cannot be read.
func excludedColumns(attributes *ast.Node) map[string]bool {
	if !ast.IsObjectLiteralExpression(attributes) || len(attributes.Properties()) != 1 {
		return nil
	}
	exclude := perfanalysis.ObjectProperty(attributes, "exclude")
	if exclude == nil || !ast.IsArrayLiteralExpression(exclude) {
		return nil
	}
	names := []*ast.Node{}
	for _, element := range exclude.Elements() {
		names = append(names, sharedmisc.UnwrapExpression(tsx.Unreparse(element)))
	}
	for _, name := range names {
		if !ast.IsStringLiteralLike(name) {
			return nil
		}
	}
	excluded := map[string]bool{}
	for _, name := range names {
		excluded[name.Text()] = true
	}
	return excluded
}

// The columns the options leave out when they can be read and leave the rest loaded on a page that
// may be large; nil for a projection or an unreadable shape (a variable, a spread, a computed
// key, a non-literal limit), which stays quiet.
func columnsLeftOut(options *ast.Node) map[string]bool {
	if options == nil {
		return map[string]bool{}
	}
	if !ast.IsObjectLiteralExpression(options) {
		return nil
	}
	excluded := map[string]bool{}
	for _, property := range options.Properties() {
		name, ok := perfanalysis.PropertyName(property)
		if !ok || name == "" {
			return nil
		}
		if name != "attributes" && name != "limit" {
			continue
		}
		if !ast.IsPropertyAssignment(property) {
			return nil
		}
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		if name == "attributes" {
			exclusions := excludedColumns(value)
			if exclusions == nil {
				return nil
			}
			excluded = exclusions
			continue
		}
		if !ast.IsNumericLiteral(value) {
			return nil
		}
		rows, isNumber := jskit.ToNumber(value.Text())
		if isNumber && rows <= collectionslist.SMALL_PAGE_ROWS {
			return nil
		}
	}
	return excluded
}

func checkSequelize(call *ast.Node, access *ast.Node, context *rule.Context) {
	method := access.Name().Text()
	if !sequelizeListMethods[method] || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, ormresolverslibrary.SEQUELIZE_PACKAGES) {
		return
	}
	excluded := columnsLeftOut(sharedmisc.UnwrapExpression(argumentAt(call, 0)))
	if excluded == nil {
		return
	}
	table := schemadrizzle.SequelizeTableOf(tsx.Unreparse(access.Expression()), context.Checker)
	if table == nil {
		return
	}
	labels := []string{}
	for _, column := range table.Columns.Values() {
		if column.Type != "" && sequelizeWideTypes[column.Type] && !excluded[column.Name] {
			labels = append(labels, column.Name+" ("+column.Type+")")
		}
	}
	if len(labels) == 0 {
		return
	}
	context.Report(
		access.Name(),
		listOverfetchSequelizeRuleID,
		method+"() has no projection and loads large columns for every row ("+strings.Join(labels, ", ")+"). Select only the fields the list needs with `attributes` and load details when one row is opened. Ignore if every field is shown.",
		"",
		nil,
	)
}
