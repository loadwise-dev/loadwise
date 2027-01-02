package source

// Fixes filter-for-existence and numeric-sort-for-extreme.

import (
	"strconv"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type existenceRewrite struct {
	replaced *ast.Node
	negate   bool
}

type extremeEnd struct {
	value *ast.Node
	last  bool
}

func lengthComparisonPositive(kind ast.Kind, threshold float64, lengthOnLeft bool) (bool, bool) {
	if threshold == 0 {
		switch kind {
		case ast.KindExclamationEqualsEqualsToken, ast.KindExclamationEqualsToken:
			return true, true
		case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken:
			return false, true
		case ast.KindGreaterThanToken:
			return true, lengthOnLeft
		case ast.KindLessThanToken:
			return true, !lengthOnLeft
		case ast.KindLessThanEqualsToken:
			return false, lengthOnLeft
		case ast.KindGreaterThanEqualsToken:
			return false, !lengthOnLeft
		}
		return false, false
	}
	if threshold == 1 {
		switch kind {
		case ast.KindGreaterThanEqualsToken:
			return true, lengthOnLeft
		case ast.KindLessThanEqualsToken:
			return true, !lengthOnLeft
		case ast.KindLessThanToken:
			return false, lengthOnLeft
		case ast.KindGreaterThanToken:
			return false, !lengthOnLeft
		}
	}
	return false, false
}

func numericLiteralValue(node *ast.Node) (float64, bool) {
	if !ast.IsNumericLiteral(node) {
		return 0, false
	}
	value, err := strconv.ParseFloat(node.Text(), 64)
	if err != nil {
		return 0, false
	}
	return value, true
}

func comparisonExistenceRewrite(length *ast.Node, comparison *ast.Node) *existenceRewrite {
	bin := comparison.AsBinaryExpression()
	lengthOnLeft := bin.Left == length
	other := bin.Right
	if !lengthOnLeft {
		other = bin.Left
	}
	threshold, ok := numericLiteralValue(other)
	if !ok {
		return nil
	}
	positive, ok := lengthComparisonPositive(bin.OperatorToken.Kind, threshold, lengthOnLeft)
	if !ok {
		return nil
	}
	return &existenceRewrite{replaced: comparison, negate: !positive}
}

func isLogicalOperation(node *ast.Node) bool {
	if node == nil || !ast.IsBinaryExpression(node) {
		return false
	}
	kind := node.AsBinaryExpression().OperatorToken.Kind
	return kind == ast.KindAmpersandAmpersandToken || kind == ast.KindBarBarToken
}

func isStatementCondition(consumer *ast.Node, expression *ast.Node) bool {
	if consumer == nil {
		return false
	}
	if (ast.IsIfStatement(consumer) || ast.IsWhileStatement(consumer) || ast.IsDoStatement(consumer)) &&
		consumer.Expression() == expression {
		return true
	}
	if ast.IsConditionalExpression(consumer) && consumer.AsConditionalExpression().Condition == expression {
		return true
	}
	return ast.IsForStatement(consumer) && consumer.AsForStatement().Condition == expression
}

func isBooleanConversionArgument(consumer *ast.Node, expression *ast.Node) bool {
	if consumer == nil || !ast.IsCallExpression(consumer) || len(consumer.Arguments()) != 1 || consumer.Arguments()[0] != expression {
		return false
	}
	return ast.IsIdentifier(consumer.Expression()) && consumer.Expression().Text() == "Boolean"
}

func existenceRewriteOf(length *ast.Node) *existenceRewrite {
	parent := tsx.Parent(length)
	if parent != nil && ast.IsBinaryExpression(parent) {
		return comparisonExistenceRewrite(length, parent)
	}
	expression := length
	for isLogicalOperation(tsx.Parent(expression)) {
		expression = tsx.Parent(expression)
	}
	consumer := tsx.Parent(expression)
	inCondition := isStatementCondition(consumer, expression) ||
		(consumer != nil && ast.IsPrefixUnaryExpression(consumer) && consumer.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken) ||
		isBooleanConversionArgument(consumer, expression)
	if !inCondition {
		return nil
	}
	return &existenceRewrite{replaced: length}
}

func filterExistenceFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil || !ast.IsPropertyAccessExpression(call.Expression()) || propertyName(call.Expression()) != "filter" {
		return nil
	}
	if len(call.Arguments()) != 1 || ast.IsOptionalChain(call) {
		return nil
	}
	// The syntax-only builder cannot verify the runtime binding of a named predicate.
	predicate := ast.SkipOuterExpressions(call.Arguments()[0], ast.OEKAll)
	if !ast.IsArrowFunction(predicate) && !ast.IsFunctionExpression(predicate) {
		return nil
	}
	length := tsx.Parent(call)
	if length == nil || !ast.IsPropertyAccessExpression(length) || length.Expression() != call || propertyName(length) != "length" {
		return nil
	}
	if length.QuestionDotToken() != nil {
		return nil
	}
	rewrite := existenceRewriteOf(length)
	if rewrite == nil {
		return nil
	}
	methodName := call.Expression().AsPropertyAccessExpression().Name()
	edits := []sitefix.Edit{
		{Start: nodeStart(source, methodName), End: methodName.End(), NewText: "some"},
	}
	if rewrite.replaced == length {
		edits = append(edits, sitefix.Edit{Start: call.End(), End: length.End()})
	} else {
		prefix := ""
		if rewrite.negate {
			prefix = "!"
		}
		edits = append(edits,
			sitefix.Edit{Start: nodeStart(source, rewrite.replaced), End: nodeStart(source, length), NewText: prefix},
			sitefix.Edit{Start: call.End(), End: rewrite.replaced.End()},
		)
	}
	return &sitefix.Result{
		Edits: edits,
		Note:  "some() stops at the first match, so the predicate must not rely on running for every element.",
	}
}

func comparatorDirection(compare *ast.Node) (ascending bool, ok bool) {
	callback := skipParenthesesOnly(compare)
	if callback == nil || (!ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback)) {
		return false, false
	}
	params := tsx.Parameters(callback)
	if len(params) != 2 {
		return false, false
	}
	first, second := params[0], params[1]
	if !ast.IsIdentifier(first.Name()) || !ast.IsIdentifier(second.Name()) {
		return false, false
	}
	body := callback.Body()
	if body != nil && ast.IsBlock(body) {
		stmts := tsx.Statements(body)
		if len(stmts) != 1 || !ast.IsReturnStatement(stmts[0]) {
			return false, false
		}
		body = stmts[0].Expression()
		if body == nil {
			return false, false
		}
	}
	result := skipParenthesesOnly(body)
	if result == nil || !ast.IsBinaryExpression(result) || result.AsBinaryExpression().OperatorToken.Kind != ast.KindMinusToken {
		return false, false
	}
	left := skipParenthesesOnly(result.AsBinaryExpression().Left)
	right := skipParenthesesOnly(result.AsBinaryExpression().Right)
	if left == nil || right == nil || !ast.IsIdentifier(left) || !ast.IsIdentifier(right) || left.Text() == right.Text() {
		return false, false
	}
	if left.Text() == first.Name().Text() && right.Text() == second.Name().Text() {
		return true, true
	}
	if left.Text() == second.Name().Text() && right.Text() == first.Name().Text() {
		return false, true
	}
	return false, false
}

func sortedArraySource(method string, receiver *ast.Node) *ast.Node {
	if method == "toSorted" {
		return receiver
	}
	if ast.IsArrayLiteralExpression(receiver) {
		elems := receiver.AsArrayLiteralExpression().Elements.Nodes
		if len(elems) != 1 {
			return nil
		}
		if ast.IsSpreadElement(elems[0]) {
			return skipParenthesesOnly(elems[0].Expression())
		}
		return nil
	}
	if ast.IsCallExpression(receiver) && len(receiver.Arguments()) == 1 &&
		ast.IsPropertyAccessExpression(receiver.Expression()) &&
		propertyName(receiver.Expression()) == "from" &&
		ast.IsIdentifier(receiver.Expression().Expression()) &&
		receiver.Expression().Expression().Text() == "Array" {
		return skipParenthesesOnly(receiver.Arguments()[0])
	}
	return nil
}

func readExtremeEnd(sortCall *ast.Node) *extremeEnd {
	sorted := outerParenthesized(sortCall)
	access := tsx.Parent(sorted)
	if access == nil {
		return nil
	}
	if ast.IsElementAccessExpression(access) && access.Expression() == sorted && access.QuestionDotToken() == nil {
		index := skipParenthesesOnly(access.AsElementAccessExpression().ArgumentExpression)
		if val, ok := numericLiteralValue(index); ok && val == 0 {
			return &extremeEnd{value: access, last: false}
		}
		return nil
	}
	if !ast.IsPropertyAccessExpression(access) || access.Expression() != sorted || propertyName(access) != "at" {
		return nil
	}
	lookup := tsx.Parent(access)
	if lookup == nil || !ast.IsCallExpression(lookup) || lookup.Expression() != access || len(lookup.Arguments()) != 1 {
		return nil
	}
	index := skipParenthesesOnly(lookup.Arguments()[0])
	if val, ok := numericLiteralValue(index); ok && val == 0 {
		return &extremeEnd{value: lookup, last: false}
	}
	if index != nil && ast.IsPrefixUnaryExpression(index) && index.AsPrefixUnaryExpression().Operator == ast.KindMinusToken {
		if val, ok := numericLiteralValue(index.AsPrefixUnaryExpression().Operand); ok && val == 1 {
			return &extremeEnd{value: lookup, last: true}
		}
	}
	return nil
}

func sortExtremeFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if call == nil || !ast.IsPropertyAccessExpression(call.Expression()) || len(call.Arguments()) != 1 {
		return nil
	}
	method := propertyName(call.Expression())
	if method != "sort" && method != "toSorted" {
		return nil
	}
	arraySource := sortedArraySource(method, skipParenthesesOnly(call.Expression().Expression()))
	verified, _ := input.Finding.Get("verifiedArraySource").(string)
	if arraySource == nil || !ast.IsIdentifier(arraySource) || verified != arraySource.Text() {
		return nil
	}
	ascending, ok := comparatorDirection(call.Arguments()[0])
	if !ok {
		return nil
	}
	end := readExtremeEnd(call)
	if end == nil {
		return nil
	}
	wantsMinimum := ascending != end.last
	comparison := ">"
	best := "max"
	if wantsMinimum {
		comparison = "<"
		best = "min"
	}
	if end.last {
		comparison += "="
	}
	array := arraySource.Text()
	assertion := ""
	if lookupTypeScriptFile.MatchString(source.FileName()) {
		assertion = "!"
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   nodeStart(source, end.value),
			End:     end.value.End(),
			NewText: array + ".reduce((" + best + ", value) => (value " + comparison + " " + best + " ? value : " + best + "), " + array + "[0]" + assertion + ")",
		}},
		RequiresReview: true,
		Note:           "Confirm the array has no holes or NaN values. The reduction can return a different result for either input.",
	}
}
