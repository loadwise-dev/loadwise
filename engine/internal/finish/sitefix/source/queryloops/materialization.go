package queryloops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	emptyParensRe    = jsre.MustCompile(`\(\s*\)$`, "")
	leadingSelectRe  = jsre.MustCompile(`^\s*SELECT`, "")
	leadingSelectIRe = jsre.MustCompile(`^\s*select\s+`, "i")
	fromClauseRe     = jsre.MustCompile(`\sfrom\s`, "i")
	trailingSemiRe   = jsre.MustCompile(`;$`, "")
)

const filterNote = "The database now compares the value: check case-insensitive collations, and Decimal, BigInt or DateTime fields that JavaScript `===` never matched."

type optionChange func(existing *ast.Node) string

type orderedOptionChanges struct {
	keys  []string
	byKey map[string]optionChange
}

func (o *orderedOptionChanges) set(key string, fn optionChange) {
	if _, exists := o.byKey[key]; !exists {
		o.keys = append(o.keys, key)
	}
	o.byKey[key] = fn
}

type chainedFindMany struct {
	call    *ast.Node
	chained *ast.Node
}

type singleResult struct {
	parameters []string
	result     *ast.Node
}

func awaitedFindMany(call *ast.Node) *ast.Node {
	if call.Expression().Name().Text() != "findMany" {
		return nil
	}
	awaited := tsx.Parent(outerParentheses(call))
	if awaited != nil && ast.IsAwaitExpression(awaited) {
		return outerParentheses(awaited)
	}
	return nil
}

func renamedCall(source *ast.SourceFile, call *ast.Node, method string) string {
	name := call.Expression().Name()
	return textWith(source, call, []sitefix.Edit{{Start: fixkit.Start(source, name), End: name.End(), NewText: method}})
}

func prismaCountMaterialization(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if !isMethodCall(call) {
		return nil
	}
	result := awaitedFindMany(call)
	if result == nil {
		return nil
	}
	access := tsx.Parent(result)
	if access == nil || !ast.IsPropertyAccessExpression(access) || access.Expression() != result || access.Name().Text() != "length" {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, access, inSlot(access, "await "+renamedCall(source, call, "count")))},
	}
}

func booleanContext(expression *ast.Node) bool {
	value := outerParentheses(expression)
	parent := tsx.Parent(value)
	if parent == nil {
		return false
	}
	if (ast.IsIfStatement(parent) && parent.AsIfStatement().Expression == value) ||
		(ast.IsWhileStatement(parent) && parent.AsWhileStatement().Expression == value) ||
		(ast.IsDoStatement(parent) && parent.AsDoStatement().Expression == value) ||
		(ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition == value) ||
		(ast.IsPrefixUnaryExpression(parent) && parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken) {
		return true
	}
	if ast.IsBinaryExpression(parent) {
		op := parent.AsBinaryExpression().OperatorToken.Kind
		if op == ast.KindAmpersandAmpersandToken || op == ast.KindBarBarToken {
			return booleanContext(parent)
		}
	}
	return false
}

func nullSafeUse(source *ast.SourceFile, identifier *ast.Node) bool {
	value := outerParentheses(identifier)
	parent := tsx.Parent(value)
	if parent == nil {
		return false
	}
	if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && parent.Expression() == value {
		return true
	}
	if booleanContext(value) {
		return true
	}
	if !ast.IsBinaryExpression(parent) || parent.AsBinaryExpression().Left != value {
		return false
	}
	op := parent.AsBinaryExpression().OperatorToken.Kind
	if op == ast.KindQuestionQuestionToken || op == ast.KindBarBarToken {
		return true
	}
	right := parent.AsBinaryExpression().Right
	return (op == ast.KindEqualsEqualsToken || op == ast.KindExclamationEqualsToken) &&
		(right.Kind == ast.KindNullKeyword || fixkit.TextOf(source, right) == "undefined")
}

func onlyNullSafeUses(source *ast.SourceFile, declaration *ast.Node) bool {
	if !ast.IsIdentifier(declaration.Name()) || tsx.Parent(declaration).AsVariableDeclarationList().Flags&ast.NodeFlagsConst == 0 {
		return false
	}
	scope := fixkit.Ancestor(declaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	if scope == nil {
		return false
	}
	name := declaration.Name()
	return !someNode(scope, func(node *ast.Node) bool {
		return ast.IsIdentifier(node) && node != name && node.Text() == name.Text() && isReference(node) && !nullSafeUse(source, node)
	})
}

func prismaFirstMaterialization(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if !isMethodCall(call) {
		return nil
	}
	result := awaitedFindMany(call)
	if result == nil {
		return nil
	}
	access := tsx.Parent(result)
	if access == nil || !ast.IsElementAccessExpression(access) || access.Expression() != result {
		return nil
	}
	first := "await " + renamedCall(source, call, "findFirst")
	outer := outerParentheses(access)
	read := tsx.Parent(outer)
	if read != nil && (ast.IsPropertyAccessExpression(read) || ast.IsElementAccessExpression(read)) && read.Expression() == outer {
		return &sitefix.Result{Edits: []sitefix.Edit{fixkit.ReplaceNode(source, access, "("+first+")")}}
	}
	if read != nil && ast.IsVariableDeclaration(read) && tsx.Unreparse(read.Initializer()) == access && onlyNullSafeUses(source, read) {
		return &sitefix.Result{Edits: []sitefix.Edit{fixkit.ReplaceNode(source, access, first)}}
	}
	return nil
}

func withOptions(source *ast.SourceFile, call *ast.Node, changes *orderedOptionChanges) (string, bool) {
	args := call.Arguments()
	if len(args) == 0 {
		added := make([]string, 0, len(changes.keys))
		for _, k := range changes.keys {
			added = append(added, changes.byKey[k](nil))
		}
		return emptyParensRe.Replace(fixkit.TextOf(source, call), func(*jsre.Match) string { return "({ " + strings.Join(added, ", ") + " })" }), true
	}
	options := args[0]
	properties := plainProperties(options)
	if properties == nil || !ast.IsObjectLiteralExpression(options) {
		return "", false
	}
	var edits []sitefix.Edit
	var appended []string
	for _, name := range changes.keys {
		fn := changes.byKey[name]
		if existing := properties.get(name); existing != nil {
			edits = append(edits, fixkit.ReplaceNode(source, existing, fn(existing)))
		} else {
			appended = append(appended, fn(nil))
		}
	}
	if len(appended) > 0 {
		props := options.AsObjectLiteralExpression().Properties.Nodes
		if len(props) > 0 {
			last := props[len(props)-1]
			edits = append(edits, sitefix.Edit{Start: last.End(), End: last.End(), NewText: ", " + strings.Join(appended, ", ")})
		} else {
			edits = append(edits, fixkit.ReplaceNode(source, options, "{ "+strings.Join(appended, ", ")+" }"))
		}
	}
	return textWith(source, call, edits), true
}

func fieldOf(expression *ast.Node, parameter string) string {
	if ast.IsPropertyAccessExpression(expression) &&
		ast.IsIdentifier(expression.Expression()) &&
		expression.Expression().Text() == parameter {
		return expression.Name().Text()
	}
	return ""
}

func findSingleResult(callback *ast.Node, arity int) *singleResult {
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return nil
	}
	params := tsx.Parameters(callback)
	if len(params) != arity {
		return nil
	}
	names := make([]string, 0, arity)
	for _, param := range params {
		if !ast.IsIdentifier(param.Name()) {
			return nil
		}
		names = append(names, param.Name().Text())
	}
	result := callback.Body()
	if result != nil && ast.IsBlock(result) {
		stmts := tsx.Statements(result)
		if len(stmts) != 1 || !ast.IsReturnStatement(stmts[0]) {
			return nil
		}
		result = stmts[0].AsReturnStatement().Expression
	}
	if result == nil || !ast.IsExpression(result) {
		return nil
	}
	return &singleResult{parameters: names, result: skipParentheses(result)}
}

func findChainedFindMany(node *ast.Node) *chainedFindMany {
	access := tsx.Parent(node)
	if access == nil {
		return nil
	}
	chained := tsx.Parent(access)
	if chained == nil || !ast.IsPropertyAccessExpression(access) || !ast.IsCallExpression(chained) || chained.Expression() != access {
		return nil
	}
	awaited := skipParentheses(access.Expression())
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := skipParentheses(awaited.AsAwaitExpression().Expression)
	if call != nil && ast.IsCallExpression(call) && isMethodCall(call) && awaitedFindMany(call) != nil {
		return &chainedFindMany{call: call, chained: chained}
	}
	return nil
}

func prismaFilterMaterialization(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	query := findChainedFindMany(input.Node)
	if query == nil || len(query.chained.Arguments()) != 1 {
		return nil
	}
	single := findSingleResult(query.chained.Arguments()[0], 1)
	if single == nil || !ast.IsBinaryExpression(single.result) ||
		single.result.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsEqualsEqualsToken {
		return nil
	}
	predicate := single.result.AsBinaryExpression()
	parameter := single.parameters[0]
	fieldSide, valueSide := predicate.Left, predicate.Right
	if fieldOf(predicate.Left, parameter) == "" {
		fieldSide, valueSide = predicate.Right, predicate.Left
	}
	field := fieldOf(fieldSide, parameter)
	value := skipParentheses(valueSide)
	literal := ast.IsStringLiteral(value) ||
		ast.IsNumericLiteral(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		(ast.IsPrefixUnaryExpression(value) &&
			value.AsPrefixUnaryExpression().Operator == ast.KindMinusToken &&
			ast.IsNumericLiteral(value.AsPrefixUnaryExpression().Operand))
	if field == "" || !literal {
		return nil
	}
	condition := "{ " + field + ": " + fixkit.TextOf(source, value) + " }"
	changes := &orderedOptionChanges{byKey: make(map[string]optionChange)}
	changes.set("where", func(existing *ast.Node) string {
		if existing == nil {
			return "where: " + condition
		}
		current := propertyValue(existing)
		return "where: { AND: [" + fixkit.TextOf(source, current) + ", " + condition + "] }"
	})
	rewritten, ok := withOptions(source, query.call, changes)
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, query.chained, inSlot(query.chained, "await "+rewritten))},
		Note:  filterNote,
	}
}

func prismaTopKMaterialization(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	query := findChainedFindMany(input.Node)
	if query == nil || len(query.chained.Arguments()) == 0 {
		return nil
	}
	single := findSingleResult(query.chained.Arguments()[0], 2)
	if single == nil || !ast.IsBinaryExpression(single.result) ||
		single.result.AsBinaryExpression().OperatorToken.Kind != ast.KindMinusToken {
		return nil
	}
	outerChained := outerParentheses(query.chained)
	access := tsx.Parent(outerChained)
	if access == nil {
		return nil
	}
	slice := tsx.Parent(access)
	if slice == nil || !ast.IsCallExpression(slice) || !ast.IsPropertyAccessExpression(access) ||
		access.Expression() != outerChained || access.Name().Text() != "slice" ||
		len(slice.Arguments()) != 2 || fixkit.TextOf(source, slice.Arguments()[0]) != "0" {
		return nil
	}
	limit := slice.Arguments()[1]
	if !ast.IsNumericLiteral(limit) {
		return nil
	}
	diff := single.result.AsBinaryExpression()
	first, second := single.parameters[0], single.parameters[1]
	ascending := fieldOf(diff.Left, first)
	field := ascending
	if field == "" {
		field = fieldOf(diff.Left, second)
	}
	rightParam := first
	dir := "desc"
	if ascending != "" {
		rightParam = second
		dir = "asc"
	}
	if field == "" || fieldOf(diff.Right, rightParam) != field {
		return nil
	}
	order := "{ " + field + ": '" + dir + "' }"
	changes := &orderedOptionChanges{byKey: make(map[string]optionChange)}
	changes.set("orderBy", func(existing *ast.Node) string {
		if existing == nil {
			return "orderBy: " + order
		}
		current := propertyValue(existing)
		rest := fixkit.TextOf(source, current)
		if ast.IsArrayLiteralExpression(current) {
			elems := current.AsArrayLiteralExpression().Elements.Nodes
			parts := make([]string, len(elems))
			for i, elem := range elems {
				parts[i] = fixkit.TextOf(source, elem)
			}
			rest = strings.Join(parts, ", ")
		}
		return "orderBy: [" + order + ", " + rest + "]"
	})
	changes.set("take", func(*ast.Node) string { return "take: " + limit.Text() })
	rewritten, ok := withOptions(source, query.call, changes)
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, slice, inSlot(slice, "await "+rewritten))},
		Note:  "Check NULL placement: the database orders NULLs itself, while the JavaScript comparator treated them as 0.",
	}
}

func pgRowsQuery(source *ast.SourceFile, rows *ast.Node) *ast.Node {
	awaited := skipParentheses(rows.Expression())
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := skipParentheses(awaited.AsAwaitExpression().Expression)
	if call == nil || !ast.IsCallExpression(call) || rows.Name().Text() != "rows" || len(call.Arguments()) == 0 {
		return nil
	}
	query := call.Arguments()[0]
	if singleLineLiteral(source, query) {
		return query
	}
	return nil
}

func sqlKeyword(sql, keyword string) string {
	if leadingSelectRe.Test(sql) {
		return jskit.ToUpperCase(keyword)
	}
	return strings.ToLower(keyword)
}

func pgFirstMaterialization(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	access := tsx.Parent(input.Node)
	if access == nil || !ast.IsElementAccessExpression(access) {
		return nil
	}
	rows := skipParentheses(access.Expression())
	if rows == nil || !ast.IsPropertyAccessExpression(rows) {
		return nil
	}
	query := pgRowsQuery(source, rows)
	if query == nil {
		return nil
	}
	sql := jskit.TrimEnd(trailingSemiRe.Replace(jskit.TrimEnd(query.Text()), func(*jsre.Match) string { return "" }))
	end := fixkit.Start(source, query) + 1 + len(sql)
	return &sitefix.Result{
		Edits: []sitefix.Edit{{Start: end, End: end, NewText: " " + sqlKeyword(query.Text(), "limit") + " 1"}},
	}
}

func pgCountMaterialization(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	length := tsx.Parent(input.Node)
	if length == nil || !ast.IsPropertyAccessExpression(length) {
		return nil
	}
	rows := skipParentheses(length.Expression())
	if rows == nil || !ast.IsPropertyAccessExpression(rows) {
		return nil
	}
	query := pgRowsQuery(source, rows)
	if query == nil {
		return nil
	}
	selMatch := leadingSelectIRe.Exec(query.Text())
	if selMatch == nil {
		return nil
	}
	remainder := query.Text()[selMatch.End():]
	fromMatch := fromClauseRe.Exec(remainder)
	if fromMatch == nil {
		return nil
	}
	list := jskit.TrimEnd(remainder[:fromMatch.Index])
	start := fixkit.Start(source, query) + 1 + selMatch.End()
	counted := sqlKeyword(query.Text(), "count") + "(*) " + sqlKeyword(query.Text(), "as") + " total"
	rowsText := textWith(source, rows, []sitefix.Edit{{Start: start, End: start + len(list), NewText: counted}})
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, length, "Number("+rowsText+"[0].total)")},
	}
}
