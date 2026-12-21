// Port of lib/performance/site-fixes/page-counts.ts (and createPairMatcher from lib/performance/orm/page-counts.ts).
package smallfixes

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverslibrary"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	pageCountMaxOneLineLen = 100
	pageCountMaxBetween    = 4
)

var (
	pageShapingMethods = map[string]bool{
		"skip": true, "take": true, "offset": true, "limit": true, "orderBy": true, "addOrderBy": true,
	}
	repositoryFilterOptions = []string{"where", "withDeleted"}
	prismaFilterOptions     = []string{"where"}
	prismaRowSetOptions     = map[string]bool{"distinct": true, "cursor": true}
	skipTakeOptions         = []string{"skip", "take"}
	sequelizeFilterOptions  = []string{"where", "include", "paranoid"}
	sequelizePageOptions    = []string{"offset", "limit"}
	sequelizeRowSetOptions  = map[string]bool{"group": true, "having": true}
	pageCountLibraryPairs   = ormresolverslibrary.CreateLibraryPairs(fixkit.IsPlainReference)
)

type paginatedPairOptions struct {
	kind          model.PageCountKind
	rowsMethod    string
	filterOptions []string
	pageOptions   []string
	extraRejected map[string]bool
}

func pageCountTextOf(node *ast.Node) string {
	return scanner.GetTextOfNode(node)
}

func awaitedConstCall(statement *ast.Node) (model.CountedCall, bool) {
	if !ast.IsVariableStatement(statement) {
		return model.CountedCall{}, false
	}
	list := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList()
	if list.Flags&ast.NodeFlagsConst == 0 {
		return model.CountedCall{}, false
	}
	decls := list.Declarations.Nodes
	if len(decls) != 1 {
		return model.CountedCall{}, false
	}
	decl := decls[0].AsVariableDeclaration()
	if !ast.IsIdentifier(decl.Name()) {
		return model.CountedCall{}, false
	}
	awaited := decl.Initializer
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return model.CountedCall{}, false
	}
	call := awaited.Expression()
	if !ast.IsCallExpression(call) {
		return model.CountedCall{}, false
	}
	callee := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(callee) || callee.AsPropertyAccessExpression().QuestionDotToken != nil {
		return model.CountedCall{}, false
	}
	access := callee.AsPropertyAccessExpression()
	return model.CountedCall{
		Name:     decl.Name().Text(),
		Call:     call,
		Method:   access.Name(),
		Receiver: access.Expression,
	}, true
}

func pageCountOptionsOf(call *ast.Node) (map[string]string, []string, bool) {
	args := tsx.Arguments(call)
	if len(args) != 1 || !ast.IsObjectLiteralExpression(args[0]) {
		return nil, nil, false
	}
	entries := map[string]string{}
	var keys []string
	for _, prop := range args[0].Properties() {
		if !ast.IsPropertyAssignment(prop) && !ast.IsShorthandPropertyAssignment(prop) {
			return nil, nil, false
		}
		nameNode := prop.Name()
		if !ast.IsIdentifier(nameNode) && !ast.IsStringLiteral(nameNode) {
			return nil, nil, false
		}
		name := nameNode.Text()
		val := name
		if ast.IsPropertyAssignment(prop) {
			val = pageCountTextOf(prop.Initializer())
		}
		if _, exists := entries[name]; !exists {
			keys = append(keys, name)
		}
		entries[name] = val
	}
	return entries, keys, true
}

func pageCountFilterOptions(call *ast.Node, allowed []string) (map[string]string, bool) {
	if len(tsx.Arguments(call)) == 0 {
		return map[string]string{}, true
	}
	entries, keys, ok := pageCountOptionsOf(call)
	if !ok {
		return nil, false
	}
	for _, k := range keys {
		if !slices.Contains(allowed, k) {
			return nil, false
		}
	}
	return entries, true
}

func pageCountSameFilter(count, rows map[string]string, names []string) bool {
	for _, name := range names {
		if count[name] != rows[name] {
			return false
		}
	}
	return true
}

func pageCountChainRoot(expression *ast.Node) *ast.Node {
	current := expression
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(tsx.Unreparse(current.Expression())) {
		access := tsx.Unreparse(current.Expression()).AsPropertyAccessExpression()
		if !pageShapingMethods[access.Name().Text()] {
			return nil
		}
		current = access.Expression
	}
	return current
}

func isPageShapingChain(expression *ast.Node) bool {
	if !ast.IsCallExpression(expression) || !ast.IsPropertyAccessExpression(tsx.Unreparse(expression.Expression())) {
		return false
	}
	root := pageCountChainRoot(expression)
	return root != nil && fixkit.IsPlainReference(root)
}

func pageCountByMethods(first, second model.CountedCall, countMethod, rowsMethod string) (model.CountedCall, model.CountedCall, bool) {
	if first.Method.Text() == countMethod && second.Method.Text() == rowsMethod {
		return first, second, true
	}
	if second.Method.Text() == countMethod && first.Method.Text() == rowsMethod {
		return second, first, true
	}
	return model.CountedCall{}, model.CountedCall{}, false
}

func pageCountBuilderPair(first, second model.CountedCall) *model.PageCountMatch {
	count, rows, ok := pageCountByMethods(first, second, "getCount", "getMany")
	if !ok {
		return nil
	}
	if len(tsx.Arguments(count.Call)) != 0 || len(tsx.Arguments(rows.Call)) != 0 {
		return nil
	}
	root := pageCountChainRoot(rows.Receiver)
	if root == nil || !fixkit.IsPlainReference(count.Receiver) || pageCountTextOf(root) != pageCountTextOf(count.Receiver) {
		return nil
	}
	return &model.PageCountMatch{
		Kind:     model.PageCountKindQueryBuilder,
		Count:    count,
		Rows:     rows,
		Receiver: count.Receiver,
	}
}

func pageCountPaginatedPair(first, second model.CountedCall, opts paginatedPairOptions) *model.PageCountMatch {
	count, rows, ok := pageCountByMethods(first, second, "count", opts.rowsMethod)
	if !ok {
		return nil
	}
	if !fixkit.IsPlainReference(count.Receiver) || pageCountTextOf(count.Receiver) != pageCountTextOf(rows.Receiver) {
		return nil
	}
	for _, arg := range tsx.Arguments(count.Call) {
		if pageCountLibraryPairs.HasEffects(arg) {
			return nil
		}
	}
	countEntries, ok := pageCountFilterOptions(count.Call, opts.filterOptions)
	if !ok {
		return nil
	}
	rowEntries, rowKeys, ok := pageCountOptionsOf(rows.Call)
	if !ok {
		return nil
	}
	hasPage := false
	for _, name := range opts.pageOptions {
		if _, ok := rowEntries[name]; ok {
			hasPage = true
			break
		}
	}
	if !hasPage {
		return nil
	}
	for _, k := range rowKeys {
		if opts.extraRejected[k] {
			return nil
		}
	}
	if !pageCountSameFilter(countEntries, rowEntries, opts.filterOptions) {
		return nil
	}
	return &model.PageCountMatch{
		Kind:     opts.kind,
		Count:    count,
		Rows:     rows,
		Receiver: count.Receiver,
	}
}

func pageCountHasCallOrAwait(node *ast.Node) bool {
	if ast.IsCallExpression(node) || ast.IsAwaitExpression(node) {
		return true
	}
	return tsx.ForEachChildUntil(node, pageCountHasCallOrAwait)
}

func isHarmlessBetween(statement *ast.Node) bool {
	if ast.IsExpressionStatement(statement) {
		return isPageShapingChain(statement.Expression())
	}
	if !ast.IsVariableStatement(statement) {
		return false
	}
	for _, decl := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
		init := decl.Initializer()
		if init == nil || pageCountHasCallOrAwait(init) {
			return false
		}
	}
	return true
}

func pageCountPairOf(first, second model.CountedCall, statements []*ast.Node) *model.PageCountPair {
	if first.Name == second.Name {
		return nil
	}
	for _, later := range statements[1:] {
		if fixkit.MentionsIdentifier(later, first.Name) {
			return nil
		}
	}
	adjacent := len(statements) == 2
	match := pageCountBuilderPair(first, second)
	if match == nil && adjacent {
		match = pageCountPaginatedPair(first, second, paginatedPairOptions{
			kind:          model.PageCountKindRepository,
			rowsMethod:    "find",
			filterOptions: repositoryFilterOptions,
			pageOptions:   skipTakeOptions,
			extraRejected: nil,
		})
	}
	if match == nil && adjacent {
		match = pageCountPaginatedPair(first, second, paginatedPairOptions{
			kind:          model.PageCountKindPrisma,
			rowsMethod:    "findMany",
			filterOptions: prismaFilterOptions,
			pageOptions:   skipTakeOptions,
			extraRejected: prismaRowSetOptions,
		})
	}
	if match == nil && adjacent {
		match = pageCountPaginatedPair(first, second, paginatedPairOptions{
			kind:          model.PageCountKindSequelize,
			rowsMethod:    "findAll",
			filterOptions: sequelizeFilterOptions,
			pageOptions:   sequelizePageOptions,
			extraRejected: sequelizeRowSetOptions,
		})
	}
	if match == nil && adjacent {
		match = pageCountLibraryPairs.MongoPair(first, second)
	}
	if match == nil && adjacent {
		match = pageCountLibraryPairs.MikroOrmPair(first, second)
	}
	if match == nil {
		return nil
	}
	return &model.PageCountPair{
		PageCountMatch: *match,
		First:          first,
		Second:         second,
		Statements:     statements,
	}
}

func matchPageCountPair(statement *ast.Node) *model.PageCountPair {
	block := tsx.Parent(statement)
	if block == nil || (!ast.IsBlock(block) && !ast.IsSourceFile(block) && !ast.IsModuleBlock(block)) {
		return nil
	}
	first, ok := awaitedConstCall(statement)
	if !ok {
		return nil
	}
	stmts := tsx.Statements(block)
	start := slices.Index(stmts, statement)
	if start < 0 {
		return nil
	}
	for index := start + 1; index < len(stmts) && index <= start+pageCountMaxBetween+1; index++ {
		nextStmt := stmts[index]
		if second, ok := awaitedConstCall(nextStmt); ok {
			pairStmts := make([]*ast.Node, 0, index-start+1)
			pairStmts = append(pairStmts, statement)
			pairStmts = append(pairStmts, stmts[start+1:index]...)
			pairStmts = append(pairStmts, nextStmt)
			return pageCountPairOf(first, second, pairStmts)
		}
		if !isHarmlessBetween(nextStmt) {
			return nil
		}
	}
	return nil
}

func pageCountWithMethod(source *ast.SourceFile, call, method *ast.Node, replacement string) string {
	text := source.Text()
	return text[fixkit.Start(source, call):fixkit.Start(source, method)] + replacement + text[method.End():call.End()]
}

func combinedCountNote(method string) string {
	return method + "() reads the page first and skips the count query when the page is not full, so short or last pages cost one query. A full page (as many rows as take), an empty page past skip, or joins with limit() still run the count as a second query after the page, one after the other as before."
}

func pageCountHasAnnotation(pair *model.PageCountPair) bool {
	first := pair.Statements[0]
	last := pair.Statements[len(pair.Statements)-1]
	for _, stmt := range []*ast.Node{first, last} {
		if ast.IsVariableStatement(stmt) {
			decls := stmt.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
			if len(decls) > 0 && tsx.DeclaredType(decls[0]) != nil {
				return true
			}
		}
	}
	return false
}

func pageCountHasModifiers(pair *model.PageCountPair) bool {
	first := pair.Statements[0]
	last := pair.Statements[len(pair.Statements)-1]
	for _, stmt := range []*ast.Node{first, last} {
		if ast.CanHaveModifiers(stmt) {
			if mods := stmt.Modifiers(); mods != nil && len(mods.Nodes) > 0 {
				return true
			}
		}
	}
	return false
}

func pageCountCommentBetween(source *ast.SourceFile, pair *model.PageCountPair) bool {
	first := pair.Statements[0]
	last := pair.Statements[len(pair.Statements)-1]
	between := source.Text()[first.End():fixkit.Start(source, last)]
	return strings.Contains(between, "//") || strings.Contains(between, "/*")
}

func pageCountReplacePair(source *ast.SourceFile, pair *model.PageCountPair, text string) *sitefix.Result {
	first := pair.Statements[0]
	last := pair.Statements[len(pair.Statements)-1]
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   fixkit.Start(source, first),
			End:     last.End(),
			NewText: text,
		}},
	}
}

func pageCountMergeIntoRows(source *ast.SourceFile, pair *model.PageCountPair, text string) *sitefix.Result {
	first := pair.Statements[0]
	last := pair.Statements[len(pair.Statements)-1]
	rowsStmt, countStmt := last, first
	if pair.Rows.Call == pair.First.Call {
		rowsStmt, countStmt = first, last
	}
	fileText := source.Text()
	countStart := fixkit.Start(source, countStmt)
	countEnd := countStmt.End()
	lineStart := fixkit.LineStart(fileText, countStart)
	lineEndRel := strings.IndexByte(fileText[countEnd:], '\n')
	lineEnd := len(fileText)
	removeEnd := len(fileText)
	if lineEndRel >= 0 {
		lineEnd = countEnd + lineEndRel
		removeEnd = lineEnd + 1
	}
	alone := jskit.Trim(fileText[lineStart:countStart]) == "" && jskit.Trim(fileText[countEnd:lineEnd]) == ""
	removal := sitefix.Edit{Start: countStart, End: countEnd, NewText: ""}
	if alone {
		removal = sitefix.Edit{Start: lineStart, End: removeEnd, NewText: ""}
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			removal,
			{Start: fixkit.Start(source, rowsStmt), End: rowsStmt.End(), NewText: text},
		},
	}
}

func pageCountPromiseAllText(source *ast.SourceFile, pair *model.PageCountPair, indentation string) string {
	firstCall := fixkit.TextOf(source, pair.First.Call)
	secondCall := fixkit.TextOf(source, pair.Second.Call)
	names := pair.First.Name + ", " + pair.Second.Name
	oneLine := "const [" + names + "] = await Promise.all([" + firstCall + ", " + secondCall + "]);"
	if !strings.Contains(firstCall, "\n") && !strings.Contains(secondCall, "\n") && tsx.UTF16Len(oneLine) <= pageCountMaxOneLineLen {
		return oneLine
	}
	return "const [" + names + "] = await Promise.all([\n" + indentation + "  " + firstCall + ",\n" + indentation + "  " + secondCall + ",\n" + indentation + "]);"
}

func pageCountFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	statement := fixkit.EnclosingStatement(input.Node)
	if statement == nil || !ast.IsVariableStatement(statement) {
		return nil
	}
	pair := matchPageCountPair(statement)
	if pair == nil || pair.First.Call != fixkit.CalleeCall(input.Node) || pageCountHasAnnotation(pair) || pageCountHasModifiers(pair) {
		return nil
	}
	if len(pair.Statements) == 2 && pageCountCommentBetween(source, pair) {
		return nil
	}
	destructuring := "const [" + pair.Rows.Name + ", " + pair.Count.Name + "] = await"
	if pair.Kind == model.PageCountKindQueryBuilder {
		text := destructuring + " " + pageCountWithMethod(source, pair.Rows.Call, pair.Rows.Method, "getManyAndCount") + ";"
		var res *sitefix.Result
		if len(pair.Statements) == 2 {
			res = pageCountReplacePair(source, pair, text)
		} else {
			res = pageCountMergeIntoRows(source, pair, text)
		}
		res.Note = combinedCountNote("getManyAndCount")
		return res
	}
	if pair.Kind == model.PageCountKindRepository {
		text := destructuring + " " + pageCountWithMethod(source, pair.Rows.Call, pair.Rows.Method, "findAndCount") + ";"
		res := pageCountReplacePair(source, pair, text)
		res.Note = combinedCountNote("findAndCount")
		return res
	}
	indent := fixkit.IndentationAt(source.Text(), fixkit.Start(source, statement))
	return pageCountReplacePair(source, pair, pageCountPromiseAllText(source, pair, indent))
}
