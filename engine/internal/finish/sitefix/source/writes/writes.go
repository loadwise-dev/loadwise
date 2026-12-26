package writes

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	prismaReadModifyWriteFix = fixkit.RequireReview(
		"The update becomes an atomic increment, so concurrent writers add up instead of overwriting each other.",
		readModifyWrite,
		nil,
	)
	prismaDependentWritesFix = fixkit.RequireReview(
		"Both writes now commit or roll back together, so a failure of the second undoes the first.",
		dependentWrites,
		nil,
	)
)

const (
	transactionParameter = "tx"
	maxInlineLines       = 14
)

var (
	valuePositionRe            = jsre.MustCompile(`(?:(?<=[\w\s)"])(?:=|<>|!=|<=|>=|<|>)|\b(?:like|ilike|limit|offset))\s*$`, "i")
	parameterizableStatementRe = jsre.MustCompile(`^[\s(]*(?:select|insert|update|delete|with)\b`, "i")
	identifierLikeExpressionRe = jsre.MustCompile(`(?:table|column|\bcol\b|field|identifier|schema|sortBy|orderBy|direction)`, "i")
	sqlHazardRe                = jsre.MustCompile(`[$\\]|--|/\*`, "")
	trailingSemicolonRe        = jsre.MustCompile(`;\s*$`, "")
	nextTokenAfterParamRe      = jsre.MustCompile(`^[\s),]`, "")
	sqlNeedsBacktickRe         = jsre.MustCompile(`['\n\r]`, "")
	splitCRLFOrLFRe            = jsre.MustCompile(`\r?\n`, "")
)

func withoutParentheses(node *ast.Node) *ast.Node {
	return tsx.SkipParentheses(node)
}

func outsideParentheses(node *ast.Node) *ast.Node {
	current := node
	for {
		parent := tsx.Parent(current)
		if parent == nil || !ast.IsParenthesizedExpression(parent) {
			break
		}
		current = parent
	}
	return current
}

func countAwaits(node *ast.Node) int {
	count := 0
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if ast.IsAwaitExpression(child) {
			count++
		}
		tsx.ForEachChild(child, visit)
	}
	visit(node)
	return count
}

func leftmostName(reference *ast.Node) string {
	current := reference
	for current != nil && ast.IsPropertyAccessExpression(current) {
		current = current.Expression()
	}
	if current != nil && ast.IsIdentifier(current) {
		return current.Text()
	}
	return "this"
}

// ---- prisma-read-modify-write ----

func incrementOperator(kind ast.Kind) string {
	switch kind {
	case ast.KindPlusToken:
		return "increment"
	case ast.KindMinusToken:
		return "decrement"
	}
	return ""
}

func fieldReadReceiver(operand *ast.Node, fieldName string) *ast.Node {
	access := withoutParentheses(operand)
	if access != nil && ast.IsPropertyAccessExpression(access) &&
		ast.IsIdentifier(access.Expression()) &&
		access.Name().Text() == fieldName {
		return access.Expression()
	}
	return nil
}

func readModifyWrite(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	property := tsx.Parent(node)
	if property == nil || !ast.IsPropertyAssignment(property) || property.Name() != node || !ast.IsIdentifier(node) {
		return nil
	}
	expression := withoutParentheses(property.Initializer())
	if expression == nil || !ast.IsBinaryExpression(expression) {
		return nil
	}
	bin := expression.AsBinaryExpression()
	operation := incrementOperator(bin.OperatorToken.Kind)
	if operation == "" {
		return nil
	}
	leftRead := fieldReadReceiver(bin.Left, node.Text())
	rightRead := fieldReadReceiver(bin.Right, node.Text())
	if (leftRead == nil) == (rightRead == nil) {
		return nil
	}
	if rightRead != nil && operation == "decrement" {
		return nil
	}
	read := leftRead
	if read == nil {
		read = rightRead
	}
	if read == nil {
		return nil
	}
	amountNode := bin.Left
	if leftRead != nil {
		amountNode = bin.Right
	}
	amount := withoutParentheses(amountNode)
	usable := ast.IsNumericLiteral(amount) ||
		(fixkit.IsPlainReference(amount) && leftmostName(amount) != read.Text() && !strings.Contains(fixkit.TextOf(source, amount), "\n"))
	if !usable {
		return nil
	}
	init := property.Initializer()
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			{
				Start:   fixkit.Start(source, init),
				End:     init.End(),
				NewText: "{ " + operation + ": " + fixkit.TextOf(source, amount) + " }",
			},
		},
		Note: "The database applies the change atomically. If the earlier read is only used for this value, it can be removed.",
	}
}

// ---- pg-dynamic-query-text ----

func templateLiteralText(source *ast.SourceFile, literal *ast.Node) string {
	text := fixkit.TextOf(source, literal)
	trimEnd := 2
	if ast.IsTemplateTail(literal) {
		trimEnd = 1
	}
	if len(text) < 1+trimEnd {
		return ""
	}
	return text[1 : len(text)-trimEnd]
}

func isQueryMethod(callee *ast.Node) bool {
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name().Text() == "query"
	}
	if ast.IsElementAccessExpression(callee) {
		arg := callee.AsElementAccessExpression().ArgumentExpression
		return ast.IsStringLiteralLike(arg) && arg.Text() == "query"
	}
	return false
}

func parameterizedSql(source *ast.SourceFile, template *ast.Node) (string, bool) {
	te := template.AsTemplateExpression()
	spans := te.TemplateSpans.Nodes
	literals := make([]string, 0, len(spans)+1)
	literals = append(literals, templateLiteralText(source, te.Head))
	for _, span := range spans {
		literals = append(literals, templateLiteralText(source, span.AsTemplateSpan().Literal))
	}
	for _, literal := range literals {
		if sqlHazardRe.Test(literal) {
			return "", false
		}
	}
	if !parameterizableStatementRe.Test(literals[0]) {
		return "", false
	}
	statementText := trailingSemicolonRe.Replace(strings.Join(literals, "?"), func(*jsre.Match) string { return "" })
	if strings.Contains(statementText, ";") {
		return "", false
	}
	var sql strings.Builder
	for i, span := range spans {
		sql.WriteString(literals[i])
		sqlStr := sql.String()
		quoted := strings.HasSuffix(sqlStr, "'") && strings.HasPrefix(literals[i+1], "'")
		if quoted {
			trimmed := sqlStr[:len(sqlStr)-1]
			sql.Reset()
			sql.WriteString(trimmed)
			literals[i+1] = literals[i+1][1:]
			sqlStr = trimmed
		}
		expr := span.AsTemplateSpan().Expression
		exprText := fixkit.TextOf(source, expr)
		isSequence := ast.IsBinaryExpression(expr) && expr.AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken
		if isSequence || strings.Contains(exprText, "\n") {
			return "", false
		}
		if !quoted && (ast.IsStringLiteralLike(expr) || identifierLikeExpressionRe.Test(exprText)) {
			return "", false
		}
		if strings.Count(sqlStr, "'")%2 != 0 || strings.Count(sqlStr, "\"")%2 != 0 {
			return "", false
		}
		if !valuePositionRe.Test(sqlStr) {
			return "", false
		}
		next := literals[i+1]
		isLast := i+1 == len(spans)
		if !nextTokenAfterParamRe.Test(next) && !(isLast && next == "") {
			return "", false
		}
		sql.WriteByte('$')
		sql.WriteString(strconv.Itoa(i + 1))
	}
	sql.WriteString(literals[len(literals)-1])
	return sql.String(), true
}

func pgDynamicQueryTextFix(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	template := fixkit.Ancestor(node, ast.IsTemplateExpression)
	if template == nil {
		return nil
	}
	call := tsx.Parent(template)
	if call == nil || !ast.IsCallExpression(call) {
		return nil
	}
	args := call.Arguments()
	if len(args) != 1 || args[0] != template {
		return nil
	}
	if !isQueryMethod(call.Expression()) {
		return nil
	}
	sql, ok := parameterizedSql(source, template)
	if !ok {
		return nil
	}
	quote := "'"
	if sqlNeedsBacktickRe.Test(sql) {
		quote = "`"
	}
	spans := template.AsTemplateExpression().TemplateSpans.Nodes
	values := make([]string, len(spans))
	for i, span := range spans {
		values[i] = fixkit.TextOf(source, span.AsTemplateSpan().Expression)
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			{
				Start:   fixkit.Start(source, template),
				End:     template.End(),
				NewText: quote + sql + quote + ", [" + strings.Join(values, ", ") + "]",
			},
		},
		Note: "Values travel as parameters, so they can no longer change the SQL text. Table and column names still need an allowlist.",
	}
}

// ---- prisma-dependent-writes ----

type prismaCreate struct {
	call    *ast.Node
	client  *ast.Node
	awaited *ast.Node
}

type createResult struct {
	name string
}

func awaitedOperand(node *ast.Node) *ast.Node {
	if ast.IsAwaitExpression(node) {
		return node.Expression()
	}
	var found *ast.Node
	tsx.ForEachChild(node, func(child *ast.Node) {
		if found == nil {
			found = awaitedOperand(child)
		}
	})
	return found
}

func prismaCreateCall(statement *ast.Node) *prismaCreate {
	if countAwaits(statement) != 1 {
		return nil
	}
	operand := awaitedOperand(statement)
	if operand == nil {
		return nil
	}
	call := withoutParentheses(operand)
	if call == nil || !ast.IsCallExpression(call) || call.AsCallExpression().QuestionDotToken != nil {
		return nil
	}
	callee := call.Expression()
	if !ast.IsPropertyAccessExpression(callee) {
		return nil
	}
	method := callee.Name().Text()
	if method != "create" && method != "createMany" {
		return nil
	}
	model := callee.Expression()
	if !ast.IsPropertyAccessExpression(model) || !fixkit.IsPlainReference(model.Expression()) {
		return nil
	}
	return &prismaCreate{call: call, client: model.Expression(), awaited: tsx.Parent(outsideParentheses(call))}
}

func declaredNameOf(statement *ast.Node) string {
	if !ast.IsVariableStatement(statement) || (statement.Modifiers() != nil && len(statement.Modifiers().Nodes) > 0) {
		return ""
	}
	list := statement.AsVariableStatement().DeclarationList
	if list.Flags&ast.NodeFlagsConst == 0 {
		return ""
	}
	decls := list.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 {
		return ""
	}
	decl := decls[0]
	if !ast.IsIdentifier(decl.Name()) || decl.Initializer() == nil {
		return ""
	}
	return decl.Name().Text()
}

func usedOutside(source *ast.SourceFile, block *ast.Node, name string, start int, end int) bool {
	used := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if used {
			return
		}
		if ast.IsIdentifier(child) && child.Text() == name && (child.End() <= start || fixkit.Start(source, child) >= end) {
			parent := tsx.Parent(child)
			isLabel := parent != nil &&
				((ast.IsPropertyAccessExpression(parent) && parent.Name() == child) ||
					(ast.IsPropertyAssignment(parent) && parent.Name() == child))
			if !isLabel {
				used = true
			}
		}
		tsx.ForEachChild(child, visit)
	}
	visit(block)
	return used
}

func awaitedCreateOf(statement *ast.Node, call *ast.Node) *createResult {
	awaited := tsx.Parent(outsideParentheses(call))
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	holder := tsx.Parent(outsideParentheses(awaited))
	if holder == nil {
		return nil
	}
	if ast.IsExpressionStatement(holder) || ast.IsReturnStatement(holder) {
		if holder == statement {
			return &createResult{}
		}
		return nil
	}
	if ast.IsVariableDeclaration(holder) {
		list := tsx.Parent(holder)
		if list != nil && ast.IsVariableDeclarationList(list) &&
			len(list.AsVariableDeclarationList().Declarations.Nodes) == 1 &&
			ast.IsVariableStatement(statement) &&
			tsx.Parent(list) == statement &&
			list.Flags&ast.NodeFlagsConst != 0 &&
			ast.IsIdentifier(holder.Name()) &&
			(statement.Modifiers() == nil || len(statement.Modifiers().Nodes) == 0) {
			return &createResult{name: holder.Name().Text()}
		}
	}
	return nil
}

func bindingFor(exposed []string) string {
	if len(exposed) == 2 {
		return "const { " + strings.Join(exposed, ", ") + " } = "
	}
	if len(exposed) == 1 {
		return "const " + exposed[0] + " = "
	}
	return ""
}

func returnFor(exposed []string) string {
	if len(exposed) == 2 {
		return "return { " + strings.Join(exposed, ", ") + " };"
	}
	if len(exposed) == 1 {
		return "return " + exposed[0] + ";"
	}
	return ""
}

type byteRange struct {
	start, end int
}

// nestedRegion is the text to move inside a transaction and the client references in it to redirect.
type nestedRegion struct {
	start, end int
	clients    []*ast.Node
}

func nestedRewrite(source *ast.SourceFile, text string, region nestedRegion, indentation string, unit string) []string {
	start, end, clients := region.start, region.end, region.clients
	replacements := make([]byteRange, len(clients))
	for i, client := range clients {
		replacements[i] = byteRange{start: fixkit.Start(source, client) - start, end: client.End() - start}
	}
	slices.SortStableFunc(replacements, func(left, right byteRange) int {
		if left.start > right.start {
			return -1
		}
		if left.start < right.start {
			return 1
		}
		return 0
	})
	body := text[start:end]
	for _, r := range replacements {
		body = body[:r.start] + transactionParameter + body[r.end:]
	}
	if fixkit.HasMultilineTemplate(source, start, end) {
		return nil
	}
	rawLines := splitCRLFOrLFRe.Split(body)
	lines := make([]string, len(rawLines))
	for i, line := range rawLines {
		if i == 0 || line == "" {
			lines[i] = line
		} else {
			lines[i] = unit + line
		}
	}
	lines[0] = indentation + unit + lines[0]
	return lines
}

func dependentWrites(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	text := input.File.Text
	call := fixkit.CalleeCall(node)
	if call == nil {
		return nil
	}
	childStatement := fixkit.Ancestor(call, func(current *ast.Node) bool {
		parent := tsx.Parent(current)
		return ast.IsStatement(current) && parent != nil && ast.IsBlock(parent)
	})
	if childStatement == nil {
		return nil
	}
	block := tsx.Parent(childStatement)
	if block == nil || !ast.IsBlock(block) {
		return nil
	}
	statements := tsx.Statements(block)
	index := slices.Index(statements, childStatement)
	if index <= 0 {
		return nil
	}
	parentStatement := statements[index-1]
	parentName := declaredNameOf(parentStatement)
	child := prismaCreateCall(childStatement)
	parent := prismaCreateCall(parentStatement)
	if parentName == "" || child == nil || parent == nil || child.call != call {
		return nil
	}
	if fixkit.TextOf(source, child.client) != fixkit.TextOf(source, parent.client) {
		return nil
	}
	childResult := awaitedCreateOf(childStatement, child.call)
	parentResult := awaitedCreateOf(parentStatement, parent.call)
	if childResult == nil || parentResult == nil || parentResult.name != parentName {
		return nil
	}
	if fixkit.MentionsIdentifier(parentStatement, transactionParameter) || fixkit.MentionsIdentifier(childStatement, transactionParameter) {
		return nil
	}
	start := fixkit.Start(source, parentStatement)
	end := childStatement.End()
	isReturn := ast.IsReturnStatement(childStatement)
	var exposed []string
	if usedOutside(source, block, parentName, start, end) {
		exposed = append(exposed, parentName)
	}
	if childResult.name != "" && usedOutside(source, block, childResult.name, start, end) {
		exposed = append(exposed, childResult.name)
	}
	if isReturn && len(exposed) > 0 {
		return nil
	}
	clientText := fixkit.TextOf(source, child.client)
	prefix := bindingFor(exposed)
	if isReturn {
		prefix = "return "
	}
	opener := prefix + "await " + clientText + ".$transaction(async (" + transactionParameter + ") => {"
	closing := returnFor(exposed)
	indentation := fixkit.IndentationAt(text, start)
	unit := "  "
	if strings.Contains(indentation, "\t") {
		unit = "\t"
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	nested := nestedRewrite(source, text, nestedRegion{start, end, []*ast.Node{child.client, parent.client}}, indentation, unit)
	closingExtra := 0
	if closing != "" {
		closingExtra = 1
	}
	if nested != nil && len(nested)+2+closingExtra <= maxInlineLines {
		lines := make([]string, 0, len(nested)+2+closingExtra)
		lines = append(lines, opener)
		lines = append(lines, nested...)
		if closing != "" {
			lines = append(lines, indentation+unit+closing)
		}
		lines = append(lines, indentation+"});")
		return &sitefix.Result{
			Edits: []sitefix.Edit{{Start: start, End: end, NewText: strings.Join(lines, eol)}},
			Note:  "Both writes now commit or roll back together; the transaction callback uses `tx` instead of the client.",
		}
	}
	openerStart := fixkit.LineStart(text, start)
	if jskit.Trim(text[openerStart:start]) != "" {
		return nil
	}
	var closingLines []string
	if closing != "" {
		closingLines = append(closingLines, indentation+unit+closing)
	}
	closingLines = append(closingLines, indentation+"});")
	closingText := strings.Join(closingLines, eol)
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			{Start: openerStart, End: openerStart, NewText: indentation + opener + eol},
			{Start: fixkit.Start(source, child.client), End: child.client.End(), NewText: transactionParameter},
			{Start: fixkit.Start(source, parent.client), End: parent.client.End(), NewText: transactionParameter},
			{Start: end, End: end, NewText: eol + closingText},
		},
		Note: "Both writes now commit or roll back together; the transaction callback uses `tx` instead of the client. Run your formatter to re-indent the wrapped statements.",
	}
}
