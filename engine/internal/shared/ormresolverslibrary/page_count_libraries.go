// Port of lib/performance/orm/page-count-libraries.ts.
package ormresolverslibrary

// count-then-page-serial pairs whose page is not one options object: a Mongoose or MongoDB
// `countDocuments(filter)` with `find(filter).skip().limit()`, and a MikroORM `count(where)` with
// `find(where, { limit, offset })`.

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Cursor and query steps that only shape or load the page, so the page counts the same documents.
var mongoPageSteps = map[string]bool{
	"skip": true, "limit": true, "sort": true, "select": true, "project": true, "lean": true, "populate": true,
	"exec": true, "toArray": true,
}
var mongoPaging = map[string]bool{"skip": true, "limit": true}

// `find` options that only shape the page; any other option may change which rows match.
var mikroOrmPageOptions = map[string]bool{
	"limit": true, "offset": true, "orderBy": true, "populate": true, "fields": true, "exclude": true,
}
var mikroOrmPaging = map[string]bool{"limit": true, "offset": true}

// LibraryPairs is the object createLibraryPairs of page-count-libraries.ts returns. Each pair function returns nil
// when the TS returns undefined.
type LibraryPairs struct {
	MongoPair    func(first model.CountedCall, second model.CountedCall) *model.PageCountMatch
	MikroOrmPair func(first model.CountedCall, second model.CountedCall) *model.PageCountMatch
	HasEffects   func(node *ast.Node) bool
}

// CreateLibraryPairs is createLibraryPairs of page-count-libraries.ts. The TS `ts` module parameter has no Go
// counterpart.
func CreateLibraryPairs(isPlainReference func(node *ast.Node) bool) LibraryPairs {
	// textOf is `node ? node.getText() : ''`.
	textOf := func(node *ast.Node) string {
		if node == nil {
			return ""
		}
		return scanner.GetTextOfNode(node)
	}

	// countFirst returns the count call first, then the other one; ok is false when the TS returns undefined.
	countFirst := func(first model.CountedCall, second model.CountedCall, countMethod string) (count model.CountedCall, rows model.CountedCall, ok bool) {
		if first.Method.Text() == countMethod {
			return first, second, true
		}
		if second.Method.Text() == countMethod {
			return second, first, true
		}
		return model.CountedCall{}, model.CountedCall{}, false
	}

	sameReceiver := func(count model.CountedCall, receiver *ast.Node) bool {
		return isPlainReference(count.Receiver) && textOf(count.Receiver) == textOf(receiver)
	}

	// A call or an update in the filter (`nextFilter()`, `{ batch: ++sequence }`) can give the count
	// and the page different values from the same text.
	var hasEffects func(node *ast.Node) bool
	hasEffects = func(node *ast.Node) bool {
		if node == nil {
			return false
		}
		effect := ast.IsCallExpression(node) ||
			ast.IsNewExpression(node) ||
			ast.IsTaggedTemplateExpression(node) ||
			ast.IsAwaitExpression(node) ||
			(ast.IsPrefixUnaryExpression(node) && isUpdateOperator(node.AsPrefixUnaryExpression().Operator)) ||
			(ast.IsPostfixUnaryExpression(node) && isUpdateOperator(node.AsPostfixUnaryExpression().Operator)) ||
			// /^(?:[-+*/%&|^]|\*\*|<<|>>>?|&&|\|\||\?\?)?=$/ is exactly the assignment operators.
			(ast.IsBinaryExpression(node) && ast.IsAssignmentOperator(node.AsBinaryExpression().OperatorToken.Kind))
		return effect || tsx.ForEachChildUntil(node, hasEffects)
	}

	sameFilter := func(countFilter *ast.Node, rowsFilter *ast.Node) bool {
		return !hasEffects(countFilter) && textOf(countFilter) == textOf(rowsFilter)
	}

	// `Model.find(filter).skip(s).limit(n)` -> the `find(filter)` call, when the chain pages.
	pagedFind := func(rows *ast.Node) (call *ast.Node, receiver *ast.Node, ok bool) {
		current := rows
		paged := false
		for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(tsx.Unreparse(current.Expression())) {
			access := tsx.Unreparse(current.Expression())
			name := access.Name().Text()
			if name == "find" {
				if paged {
					return current, access.Expression(), true
				}
				return nil, nil, false
			}
			if !mongoPageSteps[name] {
				return nil, nil, false
			}
			paged = paged || mongoPaging[name]
			current = access.Expression()
		}
		return nil, nil, false
	}

	argumentAt := func(call *ast.Node, index int) *ast.Node {
		arguments := tsx.Arguments(call)
		if index < len(arguments) {
			return arguments[index]
		}
		return nil
	}

	mongoPair := func(first model.CountedCall, second model.CountedCall) *model.PageCountMatch {
		count, rows, found := countFirst(first, second, "countDocuments")
		if !found {
			return nil
		}
		findCall, findReceiver, paged := pagedFind(rows.Call)
		if !paged || !sameReceiver(count, findReceiver) {
			return nil
		}
		if len(tsx.Arguments(count.Call)) > 1 || len(tsx.Arguments(findCall)) > 2 {
			return nil
		}
		// The driver's second argument is options (a collation changes the matches); only a Mongoose
		// projection string is safe.
		findOptions := argumentAt(findCall, 1)
		if findOptions != nil && !ast.IsStringLiteralLike(findOptions) {
			return nil
		}
		if !sameFilter(argumentAt(count.Call, 0), argumentAt(findCall, 0)) {
			return nil
		}
		return &model.PageCountMatch{Kind: model.PageCountKindMongo, Count: count, Rows: rows, Receiver: count.Receiver}
	}

	// `{ limit, offset, orderBy }`: shapes the page only, and does page.
	isPageOptions := func(options *ast.Node) bool {
		if options == nil || !ast.IsObjectLiteralExpression(options) {
			return false
		}
		names := []string{}
		for _, property := range options.Properties() {
			name := ""
			if (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property)) && ast.IsIdentifier(property.Name()) {
				name = property.Name().Text()
			}
			names = append(names, name)
		}
		everyOption := true
		anyPaging := false
		for _, name := range names {
			if !mikroOrmPageOptions[name] {
				everyOption = false
			}
			if mikroOrmPaging[name] {
				anyPaging = true
			}
		}
		return everyOption && anyPaging
	}

	// `em.count(Entity, where)` with `em.find(Entity, where, options)`, or the repository forms
	// without the entity.
	mikroOrmPair := func(first model.CountedCall, second model.CountedCall) *model.PageCountMatch {
		count, rows, found := countFirst(first, second, "count")
		if !found {
			return nil
		}
		if rows.Method.Text() != "find" || !sameReceiver(count, rows.Receiver) {
			return nil
		}
		filters := tsx.Arguments(count.Call)
		rowArguments := tsx.Arguments(rows.Call)
		if len(filters) == 0 || len(rowArguments) != len(filters)+1 {
			return nil
		}
		for index, filter := range filters {
			if !sameFilter(filter, rowArguments[index]) {
				return nil
			}
		}
		if !isPageOptions(rowArguments[len(filters)]) {
			return nil
		}
		return &model.PageCountMatch{Kind: model.PageCountKindMikroOrm, Count: count, Rows: rows, Receiver: count.Receiver}
	}

	return LibraryPairs{MongoPair: mongoPair, MikroOrmPair: mikroOrmPair, HasEffects: hasEffects}
}

func isUpdateOperator(operator ast.Kind) bool {
	return operator == ast.KindPlusPlusToken || operator == ast.KindMinusMinusToken
}
