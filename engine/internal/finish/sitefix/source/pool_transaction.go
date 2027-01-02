package source

// The pg-transaction-on-pool builder, with the statement wrapping it applies.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	poolTransactionReview = "Queries now share one checked-out connection, so a transaction that never held now " +
		"commits or rolls back as a unit."
	formatterNote = " Run your formatter to re-indent the wrapped statements."
	// maxInlineLines: longer rewrites use the in-place form.
	maxInlineLines = 14
)

var (
	referenceChecks = perfmisc.CreateReferenceChecks()
	lineBreak       = jsre.MustCompile(`\r?\n`, "")
)

func isQueryAccess(access *ast.Node) bool {
	if ast.IsPropertyAccessExpression(access) {
		return access.Name().Text() == "query"
	}
	if !ast.IsElementAccessExpression(access) {
		return false
	}
	argument := tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)
	return ast.IsStringLiteralLike(argument) && argument.Text() == "query"
}

// referencesTo is every expression in root spelled like poolText, except member names such as the pool in this.pool.
func referencesTo(input sitefix.Input, root *ast.Node, poolText string) []*ast.Node {
	var found []*ast.Node
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		candidate := ast.IsIdentifier(child) || ast.IsPropertyAccessExpression(child) ||
			child.Kind == ast.KindThisKeyword
		parent := tsx.Parent(child)
		isMemberName := parent != nil && (ast.IsPropertyAccessExpression(parent) || ast.IsPropertyAssignment(parent)) && parent.Name() == child
		if candidate && !isMemberName && textOf(input, child) == poolText {
			found = append(found, child)
			return
		}
		tsx.ForEachChild(child, visit)
	}
	visit(root)
	return found
}

func collectBindingNames(name *ast.Node, names []string) []string {
	if ast.IsIdentifier(name) {
		return append(names, name.Text())
	}
	for _, element := range name.Elements() {
		// An array hole is a binding element without a name.
		if !ast.IsOmittedExpression(element) && element.Name() != nil {
			names = collectBindingNames(element.Name(), names)
		}
	}
	return names
}

func declaredNames(statement *ast.Node) []string {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	var names []string
	for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		names = collectBindingNames(declaration.Name(), names)
	}
	return names
}

type poolUsage struct {
	poolText  string
	access    *ast.Node
	body      *ast.Node
	owner     *ast.Node
	receivers []*ast.Node
	queries   []*ast.Node
}

type transactionRegion struct {
	statements []*ast.Node
	start      int
	receivers  []*ast.Node
	rollback   *ast.Node
}

type transactionRange struct {
	first, last int
	begin       *ast.Node
	rollback    *ast.Node
}

func poolQueryCalls(receivers []*ast.Node) []*ast.Node {
	var calls []*ast.Node
	for _, receiver := range receivers {
		parent := tsx.Parent(receiver)
		if parent == nil || !isQueryAccess(parent) {
			continue
		}
		if call := tsx.Parent(parent); call != nil && ast.IsCallExpression(call) &&
			tsx.Unreparse(call.Expression()) == parent {
			calls = append(calls, call)
		}
	}
	return calls
}

func poolAccessOf(node *ast.Node) *ast.Node {
	access := tsx.Parent(node)
	if access == nil || !isQueryAccess(access) || !referenceChecks.IsPlainReference(tsx.Unreparse(access.Expression())) {
		return nil
	}
	return access
}

func poolUsageOf(input sitefix.Input, access *ast.Node) *poolUsage {
	poolText := textOf(input, tsx.Unreparse(access.Expression()))
	owner := fixkit.Ancestor(access, ast.IsFunctionLike)
	if owner == nil {
		return nil
	}
	body := owner.Body()
	if body == nil || !ast.IsBlock(body) {
		return nil
	}
	receivers := referencesTo(input, body, poolText)
	return &poolUsage{poolText: poolText, access: access, body: body, owner: owner, receivers: receivers,
		queries: poolQueryCalls(receivers)}
}

func topLevelIndex(body *ast.Node, inner *ast.Node) int {
	top := fixkit.Ancestor(inner, func(current *ast.Node) bool { return tsx.Parent(current) == body })
	if top == nil {
		return -1
	}
	return slices.Index(tsx.Statements(body), top)
}

func boundaryStatement(query *ast.Node) *ast.Node {
	awaited := tsx.Parent(query)
	if len(tsx.Arguments(query)) != 1 || query.QuestionDotToken() != nil || query.Expression().QuestionDotToken() != nil ||
		awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	statement := tsx.Parent(awaited)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	return statement
}

// Checkout precedes the entire try and release follows its handlers. A user
// finally would miss checkout failures, and cleanup awaiting pool.end() in
// either handler would wait for the connection we still hold.
func pairedTransactionHandler(body, begin, commit, rollback *ast.Node) bool {
	block := tsx.Parent(begin)
	if rollback == nil {
		return block == body && tsx.Parent(commit) == body
	}
	handler := tsx.Parent(block)
	if handler == nil || !ast.IsTryStatement(handler) || tsx.Parent(handler) != body {
		return false
	}
	guard := handler.AsTryStatement()
	if guard.TryBlock != block || guard.CatchClause == nil || guard.FinallyBlock != nil {
		return false
	}
	steps := tsx.Statements(block)
	if len(steps) < 2 || steps[0] != begin || steps[len(steps)-1] != commit {
		return false
	}
	catch := guard.CatchClause.AsCatchClause()
	statements := tsx.Statements(catch.Block)
	// Checkout failures bypass this handler. Preserve only a rollback that
	// rethrows the original error, never one which resumes normal execution.
	if len(statements) != 2 || statements[0] != rollback || catch.VariableDeclaration == nil ||
		!ast.IsIdentifier(catch.VariableDeclaration.Name()) || !ast.IsThrowStatement(statements[1]) {
		return false
	}
	thrown := tsx.Unreparse(statements[1].Expression())
	return thrown != nil && ast.IsIdentifier(thrown) && thrown.Text() == catch.VariableDeclaration.Name().Text()
}

func transactionRangeOf(usage *poolUsage) (transactionRange, bool) {
	var begin, commit, rollback *ast.Node
	for _, query := range usage.queries {
		arguments := tsx.Arguments(query)
		if len(arguments) == 0 {
			return transactionRange{}, false
		}
		sql := coreresource.TextArgument(arguments[0])
		if sql == nil || !ast.IsStringLiteralLike(sql) {
			return transactionRange{}, false
		}
		boundary := coreresource.PoolTransactionBoundary(sql.Text())
		if boundary == "" {
			continue
		}
		statement := boundaryStatement(query)
		if statement == nil || boundary == "ambiguous" {
			return transactionRange{}, false
		}
		switch boundary {
		case "begin":
			if begin != nil {
				return transactionRange{}, false
			}
			begin = statement
		case "commit":
			if begin == nil || commit != nil {
				return transactionRange{}, false
			}
			commit = statement
		case "rollback":
			if commit == nil || rollback != nil {
				return transactionRange{}, false
			}
			rollback = statement
		}
	}
	if begin == nil || commit == nil || !pairedTransactionHandler(usage.body, begin, commit, rollback) {
		return transactionRange{}, false
	}
	first := topLevelIndex(usage.body, begin)
	last := topLevelIndex(usage.body, commit)
	findingIndex := topLevelIndex(usage.body, usage.access)
	if first < 0 || findingIndex < first || findingIndex > last {
		return transactionRange{}, false
	}
	return transactionRange{first: first, last: last, begin: begin, rollback: rollback}, true
}

func mentionedByAny(statements []*ast.Node, name string) bool {
	for _, statement := range statements {
		if referenceChecks.MentionsIdentifier(statement, name) {
			return true
		}
	}
	return false
}

// declarationsUsedLater: wrapping the range in try would hide its declarations from the statements after it.
func declarationsUsedLater(region []*ast.Node, later []*ast.Node) bool {
	for _, statement := range region {
		for _, name := range declaredNames(statement) {
			if mentionedByAny(later, name) {
				return true
			}
		}
	}
	return false
}

// Returning (including closing a suspended generator) runs finally without
// passing through the generated catch that would roll back the transaction.
func exitsBeforeCommit(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	return ast.IsReturnStatement(node) || ast.IsYieldExpression(node) || tsx.ForEachChildUntil(node, exitsBeforeCommit)
}

func transactionRegionOf(input sitefix.Input, usage *poolUsage) *transactionRegion {
	span, ok := transactionRangeOf(usage)
	if !ok {
		return nil
	}
	all := tsx.Statements(usage.body)
	statements := all[span.first : span.last+1]
	regionStart := start(input, statements[0])
	regionEnd := statements[len(statements)-1].End()
	inRegion := func(child *ast.Node) bool { return start(input, child) >= regionStart && child.End() <= regionEnd }
	var receivers, queries []*ast.Node
	for _, receiver := range usage.receivers {
		if inRegion(receiver) {
			receivers = append(receivers, receiver)
		}
	}
	for _, query := range usage.queries {
		if inRegion(query) {
			queries = append(queries, query)
		}
	}
	if len(receivers) != len(queries) || len(queries) == 0 || boundaryStatement(queries[0]) != span.begin {
		return nil
	}
	if usesPoolOutsideEdit(input, usage, statements, inRegion) {
		return nil
	}
	// `finally` releases the client as soon as the block exits, so every query must have settled by then.
	for _, call := range queries {
		parent := tsx.Parent(call)
		if parent == nil || !ast.IsAwaitExpression(parent) || fixkit.Ancestor(call, ast.IsFunctionLike) != usage.owner {
			return nil
		}
	}
	if slices.ContainsFunc(statements, exitsBeforeCommit) || declarationsUsedLater(statements, all[span.last+1:]) {
		return nil
	}
	return &transactionRegion{statements: statements, start: regionStart, receivers: receivers,
		rollback: span.rollback}
}

func transactionFooter(client, unit, discard string, explicitRollback bool) []string {
	if explicitRollback {
		return []string{unit + discard + " = false;", "} finally { " + client + ".release(" + discard + "); }"}
	}
	return []string{
		"} catch (error) {",
		unit + "try { await " + client + ".query('ROLLBACK'); } catch { " + discard + " = true; }",
		unit + "throw error;",
		"} finally {",
		unit + client + ".release(" + discard + ");",
		"}",
	}
}

func eolOf(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

func unitFor(indentation string) string {
	if strings.Contains(indentation, "\t") {
		return "\t"
	}
	return "  "
}

// hasMultilineTemplate reports whether a template literal spanning lines overlaps start..end.
func hasMultilineTemplate(input sitefix.Input, regionStart int, regionEnd int) bool {
	found := false
	var visit func(child *ast.Node)
	visit = func(child *ast.Node) {
		if found || child.End() <= regionStart || start(input, child) >= regionEnd {
			return
		}
		isTemplate := ast.IsTemplateExpression(child) || ast.IsNoSubstitutionTemplateLiteral(child)
		if isTemplate && strings.Contains(textOf(input, child), "\n") {
			found = true
		} else {
			tsx.ForEachChild(child, visit)
		}
	}
	visit(input.File.Source.AsNode())
	return found
}

type wrappedStatements struct {
	edits      []sitefix.Edit
	reindented bool
}

// statementWrap is the statements from first to last with the lines to put around them and the edits to make inside.
type statementWrap struct {
	first, last    *ast.Node
	header, footer []string
	replacements   []sitefix.Edit
}

// wrapStatements wraps the statements from first to last in header and footer lines with replacements applied inside,
// re-indented when the result stays a readable hunk, else wrapped in place.
func wrapStatements(input sitefix.Input, wrap statementWrap) (wrappedStatements, bool) {
	header, footer, replacements := wrap.header, wrap.footer, wrap.replacements
	text := input.File.Text
	from := start(input, wrap.first)
	end := wrap.last.End()
	firstLineStart := lineStart(text, from)
	if !isBlank(text[firstLineStart:from]) {
		return wrappedStatements{}, false
	}
	indentation := indentationAt(text, from)
	unit := unitFor(indentation)
	eol := eolOf(text)
	outer := func(lines []string) []string {
		indented := make([]string, len(lines))
		for index, line := range lines {
			indented[index] = indentation + line
		}
		return indented
	}
	body := text[from:end]
	ordered := slices.Clone(replacements)
	slices.SortStableFunc(ordered, func(left, right sitefix.Edit) int { return right.Start - left.Start })
	for _, replacement := range ordered {
		body = body[:replacement.Start-from] + replacement.NewText + body[replacement.End-from:]
	}
	bodyLines := lineBreak.Split(body)
	if !hasMultilineTemplate(input, from, end) && len(header)+len(bodyLines)+len(footer) <= maxInlineLines {
		lines := outer(header)
		for index, line := range bodyLines {
			switch {
			case index == 0:
				lines = append(lines, indentation+unit+line)
			case line == "":
				lines = append(lines, line)
			default:
				lines = append(lines, unit+line)
			}
		}
		lines = append(lines, outer(footer)...)
		return wrappedStatements{
			edits:      []sitefix.Edit{{Start: from, End: end, NewText: strings.Join(lines, eol)[len(indentation):]}},
			reindented: true,
		}, true
	}
	edits := []sitefix.Edit{{Start: firstLineStart, End: firstLineStart, NewText: strings.Join(outer(header), eol) + eol}}
	edits = append(edits, replacements...)
	edits = append(edits, sitefix.Edit{Start: end, End: end, NewText: eol + strings.Join(outer(footer), eol)})
	return wrappedStatements{edits: edits}, true
}

func wrapPoolTransaction(input sitefix.Input, region *transactionRegion, poolText string, client string,
	taken map[string]bool) *sitefix.Result {
	unit := unitFor(indentationAt(input.File.Text, region.start))
	discard, ok := freshName(taken, "discardClient")
	if !ok {
		return nil
	}
	header := []string{"const " + client + " = await " + poolText + ".connect();"}
	explicitRollback := region.rollback != nil
	if explicitRollback {
		header = append(header, "let "+discard+" = true;")
	} else {
		header = append(header, "let "+discard+" = false;")
	}
	header = append(header, "try {")
	replacements := make([]sitefix.Edit, len(region.receivers))
	for index, receiver := range region.receivers {
		replacements[index] = sitefix.Edit{Start: start(input, receiver), End: receiver.End(), NewText: client}
	}
	if explicitRollback {
		// Preserve the user's catch and rethrow. Only a settled rollback makes
		// the client reusable if the catch exits by throwing the original error.
		end := region.rollback.End()
		separator := " "
		if input.File.Text[end-1] != ';' {
			separator = "; "
		}
		replacements = append(replacements, sitefix.Edit{Start: end, End: end, NewText: separator + discard + " = false;"})
	}
	wrapped, ok := wrapStatements(input, statementWrap{
		first: region.statements[0], last: region.statements[len(region.statements)-1],
		header: header, footer: transactionFooter(client, unit, discard, explicitRollback), replacements: replacements,
	})
	if !ok {
		return nil
	}
	note := "BEGIN through COMMIT now run on one checked-out connection, released in `finally`."
	if !explicitRollback {
		note += " A failed rollback discards the connection and preserves the original error."
	}
	if !wrapped.reindented {
		note += formatterNote
	}
	return finished(wrapped.edits, poolTransactionReview+" "+note)
}

// transactionOnPool is the builder before its requireReview wrapper.
func transactionOnPool(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	access := poolAccessOf(input.Node)
	if access == nil {
		return nil
	}
	usage := poolUsageOf(input, access)
	if usage == nil {
		return nil
	}
	region := transactionRegionOf(input, usage)
	if region == nil {
		return nil
	}
	taken := identifiersIn(input.File.Source)
	client, ok := freshName(taken, "client")
	if !ok {
		return nil
	}
	return wrapPoolTransaction(input, region, usage.poolText, client, taken)
}
