package secinput

import (
	"encoding/json"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const equalityNote = "`$eq` matches the value literally, so an object sent by a caller no longer acts as query operators. A scalar value matches exactly as before."

var (
	quoteCharRe    = jsre.MustCompile(`['"]`, "g")
	endsQuoteRe    = jsre.MustCompile(`["`+"`"+`]$`, "")
	startsQuoteRe  = jsre.MustCompile(`^["`+"`"+`]`, "")
	endsAnyQuoteRe = jsre.MustCompile(`['"`+"`"+`]$`, "")
	startsAnyQuote = jsre.MustCompile(`^['"`+"`"+`]`, "")
	regexMethods   = jskit.NewSet("match", "matchAll", "search")
)

func filterProperty(node *ast.Node, source *ast.SourceFile) *ast.Node {
	for current := node; current != nil && tsx.Parent(current) != nil; current = tsx.Parent(current) {
		parent := tsx.Parent(current)
		if ast.IsPropertyAssignment(parent) && parent.Initializer() == current {
			return parent
		}
		if ast.IsShorthandPropertyAssignment(parent) && parent.Name() == current {
			return parent
		}
		if fixkit.Start(source, parent) != fixkit.Start(source, current) {
			return nil
		}
	}
	return nil
}

func wrapInEquality(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	property := filterProperty(input.Node, source)
	if property == nil || tsx.Parent(property) == nil || !ast.IsObjectLiteralExpression(tsx.Parent(property)) {
		return nil
	}
	nameText := quoteCharRe.Replace(fixkit.TextOf(source, property.Name()), func(*jsre.Match) string { return "" })
	if strings.HasPrefix(nameText, "$") {
		return nil
	}
	if ast.IsShorthandPropertyAssignment(property) {
		name := fixkit.TextOf(source, property.Name())
		return &sitefix.Result{
			Edits: []sitefix.Edit{fixkit.ReplaceNode(source, property, name+": { $eq: "+name+" }")},
			Note:  equalityNote,
		}
	}
	init := property.Initializer()
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, init, "{ $eq: "+fixkit.TextOf(source, init)+" }")},
		Note:  equalityNote,
	}
}

func regexFromInputFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	start := fixkit.Start(source, input.Node)
	patternArg := input.Node
	for tsx.Parent(patternArg) != nil && fixkit.Start(source, tsx.Parent(patternArg)) == start {
		patternArg = tsx.Parent(patternArg)
	}
	owner := tsx.Parent(patternArg)
	if owner == nil || (!ast.IsNewExpression(owner) && !ast.IsCallExpression(owner)) ||
		len(owner.Arguments()) == 0 || owner.Arguments()[0] != patternArg {
		return nil
	}
	callee := ast.SkipOuterExpressions(owner.Expression(), ast.OEKAll)
	method := ""
	if ast.IsPropertyAccessExpression(callee) {
		method = callee.Name().Text()
	} else if ast.IsElementAccessExpression(callee) {
		arg := callee.AsElementAccessExpression().ArgumentExpression
		if arg != nil && ast.IsStringLiteralLike(arg) {
			method = arg.Text()
		}
	}
	supported := (ast.IsIdentifier(callee) && callee.Text() == "RegExp") ||
		(ast.IsCallExpression(owner) && method != "" && regexMethods.Has(method))
	if !supported || ast.IsSpreadElement(patternArg) || ast.IsStringLiteralLike(patternArg) || ast.IsRegularExpressionLiteral(patternArg) {
		return nil
	}
	exprText := fixkit.TextOf(source, patternArg)
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, patternArg, "String("+exprText+").replace(/[.*+?^${}()|[\\]\\\\]/g, '\\\\$&')")},
		Note:  "Escapes RegExp metacharacters, so the input now matches as literal text instead of as a pattern.",
	}
}

func openSqlQuote(text string) int {
	open := -1
	for i := 0; i < len(text); i++ {
		ch := text[i]
		if open < 0 {
			if strings.HasPrefix(text[i:], "--") || strings.HasPrefix(text[i:], "/*") || ch == '#' {
				return i
			}
			if ch == '\'' || ch == '"' || ch == '`' {
				open = i
			}
		} else if ch == '\\' || (ch == text[open] && i+1 < len(text) && text[i+1] == ch) {
			i++
		} else if ch == text[open] {
			open = -1
		}
	}
	return open
}

func textArgumentCall(node *ast.Node, source *ast.SourceFile) *ast.Node {
	start := fixkit.Start(source, node)
	argument := node
	for tsx.Parent(argument) != nil && !ast.IsCallExpression(tsx.Parent(argument)) && fixkit.Start(source, tsx.Parent(argument)) == start {
		argument = tsx.Parent(argument)
	}
	call := tsx.Parent(argument)
	if call != nil && ast.IsCallExpression(call) && len(call.Arguments()) > 0 && call.Arguments()[0] == argument {
		return call
	}
	return nil
}

func parameterizeTemplate(template *ast.Node, source *ast.SourceFile, placeholderFor func(int) string) (sqlJSON string, params []string, ok bool) {
	tmpl := template.AsTemplateExpression()
	if strings.Contains(tmpl.Head.Text(), "?") {
		return "", nil, false
	}
	for _, span := range tmpl.TemplateSpans.Nodes {
		if strings.Contains(span.AsTemplateSpan().Literal.Text(), "?") {
			return "", nil, false
		}
	}
	sql := tmpl.Head.Text()
	for index, spanNode := range tmpl.TemplateSpans.Nodes {
		span := spanNode.AsTemplateSpan()
		nextLiteral := span.Literal.Text()
		if endsQuoteRe.Test(sql) || startsQuoteRe.Test(nextLiteral) {
			return "", nil, false
		}
		open := openSqlQuote(sql)
		if open >= 0 {
			if open != len(sql)-1 || strings.HasPrefix(nextLiteral, "''") {
				return "", nil, false
			}
			if !strings.HasSuffix(sql, "'") || !strings.HasPrefix(nextLiteral, "'") {
				return "", nil, false
			}
			sql = sql[:len(sql)-1]
			nextLiteral = nextLiteral[1:]
		} else if strings.HasPrefix(nextLiteral, "'") {
			return "", nil, false
		}
		sql += placeholderFor(index+1) + nextLiteral
		expr := span.Expression
		exprText := fixkit.TextOf(source, expr)
		if ast.IsBinaryExpression(expr) && expr.AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken {
			exprText = "(" + exprText + ")"
		}
		params = append(params, exprText)
	}
	if len(params) == 0 || openSqlQuote(sql) >= 0 {
		return "", nil, false
	}
	encoded, err := json.Marshal(sql)
	if err != nil {
		return "", nil, false
	}
	return string(encoded), params, true
}

func mysqlDynamicQueryRaw(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := textArgumentCall(input.Node, source)
	if call == nil || len(call.Arguments()) != 1 {
		return nil
	}
	arg := ast.SkipOuterExpressions(call.Arguments()[0], ast.OEKAll)
	if arg == nil || !ast.IsTemplateExpression(arg) {
		return nil
	}
	sqlJSON, params, ok := parameterizeTemplate(arg, source, func(int) string { return "?" })
	if !ok {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, call.Arguments()[0], sqlJSON+", ["+strings.Join(params, ", ")+"]")},
		Note:  "Parameterizes template interpolations with `?` placeholders.",
	}
}

func hasQuotedInterpolation(template *ast.Node) bool {
	tmpl := template.AsTemplateExpression()
	before := tmpl.Head.Text()
	for _, spanNode := range tmpl.TemplateSpans.Nodes {
		span := spanNode.AsTemplateSpan()
		lit := span.Literal.Text()
		if openSqlQuote(before) >= 0 || endsAnyQuoteRe.Test(before) || startsAnyQuote.Test(lit) {
			return true
		}
		before = lit
	}
	return false
}

func prismaRawUnsafeRaw(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := textArgumentCall(input.Node, source)
	if call == nil || len(call.Arguments()) != 1 {
		return nil
	}
	callee := ast.SkipOuterExpressions(call.Expression(), ast.OEKAll)
	if callee == nil || !ast.IsPropertyAccessExpression(callee) || ast.IsOptionalChain(call) || ast.IsOptionalChain(callee) {
		return nil
	}
	method := callee.Name().Text()
	safeMethod := ""
	switch method {
	case "$queryRawUnsafe":
		safeMethod = "$queryRaw"
	case "$executeRawUnsafe":
		safeMethod = "$executeRaw"
	default:
		return nil
	}
	arg := ast.SkipOuterExpressions(call.Arguments()[0], ast.OEKAll)
	if arg == nil || !ast.IsTemplateExpression(arg) || hasQuotedInterpolation(arg) {
		return nil
	}
	typeArgs := ""
	if list := call.AsCallExpression().TypeArguments; list != nil && len(list.Nodes) > 0 {
		typeArgs = "<" + source.Text()[list.Pos():list.End()] + ">"
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(source, call, fixkit.TextOf(source, callee.Expression())+"."+safeMethod+typeArgs+fixkit.TextOf(source, arg))},
		Note:  "Replaces `$queryRawUnsafe` / `$executeRawUnsafe` with a tagged template literal so Prisma parameterizes interpolated values.",
	}
}

var (
	nosqlOperatorFix = fixkit.RequireReview(
		"A caller that sends query operators in this field now matches nothing, so intended operator use breaks.",
		wrapInEquality,
		nil,
	)
	regexFromInputWrappedFix = fixkit.RequireReview(
		"A caller that sends a pattern on purpose, such as a wildcard or alternation search, now gets a literal match.",
		regexFromInputFix,
		nil,
	)
	mysqlDynamicQueryFix = fixkit.RequireReview(
		"Verify interpolated expressions are column values rather than SQL identifiers or keywords.",
		mysqlDynamicQueryRaw,
		nil,
	)
	prismaRawUnsafeFix = fixkit.RequireReview(
		"Verify interpolated expressions are SQL values rather than table or column identifiers.",
		prismaRawUnsafeRaw,
		nil,
	)
)
