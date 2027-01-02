package queryloops

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	createManyNote  = "createMany inserts every row in one statement: it returns only a count, runs no nested writes, and one failing row now rejects the whole batch."
	transactionNote = "The writes now run in one transaction: if one fails, the earlier ones roll back instead of staying applied."
)

var (
	prismaModes = map[string]string{
		"findUnique": "one",
		"findFirst":  "one",
		"findMany":   "list",
		"count":      "count",
		"aggregate":  "aggregate",
	}
	prismaAggregates   = jskit.NewSet("_avg", "_sum", "_min", "_max", "_count")
	prismaWriteMethods = jskit.NewSet("create", "update", "upsert", "delete")
	prismaNameRe       = jsre.MustCompile(`prisma`, "i")
	trailingSRe        = jsre.MustCompile(`s$`, "")
)

type loopWriteSite struct {
	forOfLoopBinding
	statement *ast.Node
}

func selectingKey(sourceFile *ast.SourceFile, selectProp *ast.Node, field string) (added bool, text string, ok bool) {
	if !ast.IsPropertyAssignment(selectProp) {
		return false, "", false
	}
	selected := plainProperties(selectProp.Initializer())
	if selected == nil {
		return false, "", false
	}
	if current := selected.get(field); current != nil {
		if ast.IsPropertyAssignment(current) && current.Initializer().Kind == ast.KindTrueKeyword {
			return false, "", true
		}
		return false, "", false
	}
	fields := make([]string, 0, selected.size()+1)
	for _, k := range selected.keys {
		fields = append(fields, fixkit.TextOf(sourceFile, selected.get(k)))
	}
	fields = append(fields, field+": true")
	return true, "select: { " + strings.Join(fields, ", ") + " }", true
}

func emptyAggregate(options *orderedProps) (string, bool) {
	var parts []string
	for _, name := range options.keys {
		if name == "where" {
			continue
		}
		prop := options.get(name)
		if !ast.IsPropertyAssignment(prop) || !prismaAggregates.Has(name) {
			return "", false
		}
		fields := plainProperties(prop.Initializer())
		if fields.size() == 0 {
			return "", false
		}
		empty := "null"
		if name == "_count" {
			empty = "0"
		}
		fieldParts := make([]string, 0, fields.size())
		for _, fk := range fields.keys {
			fv := fields.get(fk)
			if !ast.IsPropertyAssignment(fv) || fv.Initializer().Kind != ast.KindTrueKeyword {
				return "", false
			}
			fieldParts = append(fieldParts, fk+": "+empty)
		}
		parts = append(parts, name+": { "+strings.Join(fieldParts, ", ")+" }")
	}
	if len(parts) == 0 {
		return "", false
	}
	return "{ " + strings.Join(parts, ", ") + " }", true
}

func prismaLookup(call *ast.Node, input sitefix.Input) *sitefix.Result {
	sourceFile := input.File.Source
	delegate := call.Expression().Expression()
	mode, ok := prismaModes[call.Expression().Name().Text()]
	if !ok || !ast.IsPropertyAccessExpression(delegate) || !fixkit.IsPlainReference(delegate) || len(call.Arguments()) != 1 {
		return nil
	}
	site := loopLookup(sourceFile, call)
	if site == nil {
		return nil
	}
	// An included collection may already have the data this read fetches.
	// A generated batch could silently change which snapshot is observed.
	if mode == "list" && input.Finding != nil && ast.IsPropertyAccessExpression(site.loop.AsForInOrOfStatement().Expression) &&
		findingString(input.Finding, "confidenceReason") == evidence.PrismaSerialRowRead {
		return nil
	}
	options := plainProperties(call.Arguments()[0])
	where := options.get("where")
	if options == nil || where == nil || !ast.IsPropertyAssignment(where) {
		return nil
	}
	key := itemKeyFilter(sourceFile, where.Initializer(), site.keySite())
	if key == nil {
		return nil
	}
	keys, okKeys := itemKeys(sourceFile, site, key.perItem)
	if !okKeys {
		return nil
	}
	delegateText := fixkit.TextOf(sourceFile, delegate)
	workNotes, okNotes := loopWorkNote(sourceFile, site, delegateText, receiverRoot(sourceFile, delegate), key.perItem)
	if !okNotes {
		return nil
	}
	model := delegate.Name().Text()
	condition := whereWith(sourceFile, key, "{ in: "+keys+" }")
	if mode == "count" || mode == "aggregate" {
		empty := "0"
		extra := "_count: { _all: true }"
		if mode == "count" && options.size() != 1 {
			return nil
		}
		if mode == "aggregate" {
			var okEmpty bool
			empty, okEmpty = emptyAggregate(options)
			if !okEmpty {
				return nil
			}
			others := invariantOptions(sourceFile, options, site.keySite(), prismaAggregates)
			if others == nil {
				return nil
			}
			extra = strings.Join(others.values(), ", ")
		}
		suffix := "Totals"
		if mode == "count" {
			suffix = "Counts"
		}
		groups := usableName(sourceFile, model+suffix)
		byKey := ""
		if groups != "" {
			byKey = usableName(sourceFile, trailingSRe.Replace(groups, func(*jsre.Match) string { return "" })+"By"+capitalized(key.field))
		}
		if byKey == "" {
			return nil
		}
		value := "row"
		if mode == "count" {
			value = "row._count._all"
		}
		notes := append([]string{mapKeyNote}, workNotes...)
		return &sitefix.Result{
			Edits: []sitefix.Edit{
				fixkit.InsertLinesBefore(sourceFile, site.loop, []string{
					"const " + groups + " = await " + delegateText + ".groupBy({ by: ['" + key.field + "'], where: " + condition + ", " + extra + " });",
					"const " + byKey + " = new Map(" + groups + ".map((row) => [row." + key.field + ", " + value + "]" + asConst(sourceFile) + "));",
				}),
				fixkit.ReplaceNode(sourceFile, site.awaited, inSlot(site.awaited, byKey+".get("+fixkit.TextOf(sourceFile, key.value)+") ?? "+empty)),
			},
			Note: joinNotes(notes),
		}
	}
	allowed := jskit.NewSet("select", "include")
	if mode == "list" {
		allowed.Add("orderBy")
	}
	others := invariantOptions(sourceFile, options, site.keySite(), allowed)
	if others == nil {
		return nil
	}
	selectAdded := false
	if selectProp := options.get("select"); selectProp != nil {
		var selectText string
		var okSel bool
		selectAdded, selectText, okSel = selectingKey(sourceFile, selectProp, key.field)
		if !okSel {
			return nil
		}
		if selectAdded {
			others.set("select", selectText)
		}
	}
	fetchArgs := append([]string{"where: " + condition}, others.values()...)
	fetchLine := delegateText + ".findMany({ " + strings.Join(fetchArgs, ", ") + " })"
	if mode == "list" {
		nullNote := ""
		if !ownIdKey(key.value) {
			nullNote = nullKeyNote
		}
		selNote := ""
		if selectAdded {
			selNote = "The select now also reads `" + key.field + "` to group rows by item."
		}
		notes := append([]string{groupedKeyNote, nullNote, selNote}, workNotes...)
		return groupedLookup(lookupRewrite{
			site:       site,
			sourceFile: sourceFile,
			rowsBase:   plural(model),
			rowName:    model,
			field:      key.field,
			keyValue:   key.value,
			fetchLine:  fetchLine,
			note:       joinNotes(notes),
		})
	}
	unique := call.Expression().Name().Text() == "findUnique" || key.field == "id"
	dupNote := ""
	if !unique {
		dupNote = duplicateKeyNote
	}
	selNote := ""
	if selectAdded {
		selNote = "The select now also reads `" + key.field + "` to match rows to items."
	}
	notes := append([]string{mapKeyNote, dupNote, selNote}, workNotes...)
	return keyedLookup(lookupRewrite{
		site:       site,
		sourceFile: sourceFile,
		rowsBase:   plural(model),
		rowName:    model,
		field:      key.field,
		keyValue:   key.value,
		fetchLine:  fetchLine,
		note:       joinNotes(notes),
	}, "null", unique)
}

// HoldsNestedValue reports whether row data holds an object, a function or an await below its top level.
func HoldsNestedValue(data *ast.Node) bool {
	return someNode(data, func(node *ast.Node) bool {
		return node != data && (ast.IsObjectLiteralExpression(node) || ast.IsFunctionLike(node) || ast.IsAwaitExpression(node))
	})
}

func flatData(options *ast.Node) *ast.Node {
	props := plainProperties(options)
	if props.size() != 1 {
		return nil
	}
	data := props.get("data")
	if data == nil || !ast.IsPropertyAssignment(data) || !ast.IsObjectLiteralExpression(data.Initializer()) {
		return nil
	}
	if HoldsNestedValue(data.Initializer()) {
		return nil
	}
	return data.Initializer()
}

func reindent(text, from, to string) string {
	lines := strings.Split(text, "\n")
	for i := 1; i < len(lines); i++ {
		if strings.HasPrefix(lines[i], from) {
			lines[i] = to + lines[i][len(from):]
		}
	}
	return strings.Join(lines, "\n")
}

func findLoopWrite(sourceFile *ast.SourceFile, call *ast.Node) *loopWriteSite {
	iteration := fixkit.EnclosingIteration(call)
	if iteration == nil || iteration.IsCallback() {
		return nil
	}
	site := forOfBinding(sourceFile, iteration.Node)
	if site == nil {
		return nil
	}
	body := site.loop.AsForInOrOfStatement().Statement
	stmt := body
	if ast.IsBlock(body) {
		stmts := tsx.Statements(body)
		if len(stmts) == 1 {
			stmt = stmts[0]
		}
	}
	parent := tsx.Parent(call)
	if !ast.IsExpressionStatement(stmt) || stmt.AsExpressionStatement().Expression != parent || !ast.IsAwaitExpression(parent) {
		return nil
	}
	return &loopWriteSite{forOfLoopBinding: *site, statement: stmt}
}

// loopRewrite is how a write loop becomes one call: inner is what each iteration passes, whole the short form over the
// mapped items, and the rest the text put around the items in the long form.
type loopRewrite struct {
	inner                 *ast.Node
	whole                 func(string) string
	innerOpen, innerClose string
	head, tail            string
}

func wrapLoop(sourceFile *ast.SourceFile, site *loopWriteSite, rewrite loopRewrite) []sitefix.Edit {
	inner := rewrite.inner
	text := sourceFile.Text()
	loopStart := fixkit.Start(sourceFile, site.loop)
	innerStart := fixkit.Start(sourceFile, inner)
	if fixkit.HasCommentBetween(text, loopStart, innerStart) || fixkit.HasCommentBetween(text, inner.End(), site.loop.End()) {
		return nil
	}
	loopText := fixkit.TextOf(sourceFile, site.loop)
	innerText := reindent(fixkit.TextOf(sourceFile, inner), indentationOf(sourceFile, site.statement), indentationOf(sourceFile, site.loop))
	items := mapItems(sourceFile, site.forOfLoopBinding, innerText)
	if len(strings.Split(loopText, "\n")) <= 6 {
		return []sitefix.Edit{fixkit.ReplaceNode(sourceFile, site.loop, rewrite.whole(items))}
	}
	open, closeText := mapParts(sourceFile, site.forOfLoopBinding, fixkit.TextOf(sourceFile, inner))
	return []sitefix.Edit{
		{Start: loopStart, End: innerStart, NewText: rewrite.head + open + rewrite.innerOpen},
		{Start: inner.End(), End: site.loop.End(), NewText: rewrite.innerClose + closeText + rewrite.tail},
	}
}

func prismaCreateManyFromMap(sourceFile *ast.SourceFile, call *ast.Node, iteration *fixkit.Iteration, data *ast.Node, createMany func(string) string) *sitefix.Result {
	mapCall, callback := iteration.Node, iteration.Callback
	all := tsx.Parent(mapCall)
	if all == nil {
		return nil
	}
	awaited := tsx.Parent(all)
	if iteration.Method != "map" || !ast.IsArrowFunction(callback) {
		return nil
	}
	params := tsx.Parameters(callback)
	if len(params) != 1 || !ast.IsIdentifier(params[0].Name()) || params[0].Initializer() != nil || params[0].AsParameterDeclaration().DotDotDotToken != nil {
		return nil
	}
	if len(mapCall.Arguments()) != 1 || !ast.IsPropertyAccessExpression(mapCall.Expression()) ||
		!fixkit.IsPlainReference(mapCall.Expression().Expression()) || !onlyCreates(callback, call) {
		return nil
	}
	if !ast.IsCallExpression(all) || fixkit.TextOf(sourceFile, all.Expression()) != "Promise.all" || len(all.Arguments()) != 1 {
		return nil
	}
	if awaited == nil || !ast.IsAwaitExpression(awaited) || tsx.Parent(awaited) == nil || !ast.IsExpressionStatement(tsx.Parent(awaited)) {
		return nil
	}
	parameter := params[0].Name().Text()
	if _, ok := readsOnly(data, parameter, localNames(callback.Body())); !ok {
		return nil
	}
	items := fixkit.TextOf(sourceFile, mapCall.Expression()) + "((" + fixkit.TextOf(sourceFile, params[0]) + ") => (" + fixkit.TextOf(sourceFile, data) + "))"
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(sourceFile, awaited, createMany(items))},
		Note:           createManyNote,
		RequiresReview: true,
	}
}

func onlyCreates(callback, call *ast.Node) bool {
	outer := call
	if parent := tsx.Parent(call); parent != nil && ast.IsAwaitExpression(parent) {
		outer = parent
	}
	if callback.Body() == outer {
		return true
	}
	if !ast.IsBlock(callback.Body()) {
		return false
	}
	stmts := tsx.Statements(callback.Body())
	if len(stmts) != 1 {
		return false
	}
	stmt := stmts[0]
	return (ast.IsExpressionStatement(stmt) && stmt.AsExpressionStatement().Expression == outer && outer != call) ||
		(ast.IsReturnStatement(stmt) && tsx.Unreparse(stmt.Expression()) == outer)
}

func prismaCreateMany(sourceFile *ast.SourceFile, call *ast.Node) *sitefix.Result {
	delegate := call.Expression().Expression()
	if len(call.Arguments()) != 1 || !ast.IsPropertyAccessExpression(delegate) || !fixkit.IsPlainReference(delegate) {
		return nil
	}
	data := flatData(call.Arguments()[0])
	if data == nil {
		return nil
	}
	delegateText := fixkit.TextOf(sourceFile, delegate)
	createMany := func(items string) string { return "await " + delegateText + ".createMany({ data: " + items + " })" }
	if iteration := fixkit.EnclosingIteration(call); iteration != nil && iteration.IsCallback() {
		return prismaCreateManyFromMap(sourceFile, call, iteration, data, createMany)
	}
	site := findLoopWrite(sourceFile, call)
	if site == nil {
		return nil
	}
	if _, ok := readsOnlyNames(data, site.names, site.locals); !ok {
		return nil
	}
	edits := wrapLoop(sourceFile, site, loopRewrite{
		inner: data, whole: func(items string) string { return createMany(items) + ";" },
		innerOpen: "(", innerClose: ")", head: "await " + delegateText + ".createMany({ data: ", tail: " });",
	})
	if edits == nil {
		return nil
	}
	return &sitefix.Result{Edits: edits, Note: createManyNote, RequiresReview: true}
}

func isTransactionCallbackParameter(client *ast.Node) bool {
	for scope := tsx.Parent(client); scope != nil; scope = tsx.Parent(scope) {
		if !ast.IsFunctionLike(scope) {
			continue
		}
		declares := false
		for _, param := range tsx.Parameters(scope) {
			if ast.IsIdentifier(param.Name()) && param.Name().Text() == client.Text() {
				declares = true
				break
			}
		}
		if !declares {
			continue
		}
		call := tsx.Parent(scope)
		return call != nil && ast.IsCallExpression(call) &&
			ast.IsPropertyAccessExpression(call.Expression()) &&
			call.Expression().Name().Text() == "$transaction"
	}
	return false
}

func prismaClientOf(sourceFile *ast.SourceFile, delegate *ast.Node) string {
	if !ast.IsPropertyAccessExpression(delegate) || !fixkit.IsPlainReference(delegate) {
		return ""
	}
	client := delegate.Expression()
	name := fixkit.TextOf(sourceFile, client)
	if ast.IsPropertyAccessExpression(client) {
		name = client.Name().Text()
	}
	if prismaNameRe.Test(name) && !(ast.IsIdentifier(client) && isTransactionCallbackParameter(client)) {
		return fixkit.TextOf(sourceFile, client)
	}
	return ""
}

func prismaWriteTransaction(sourceFile *ast.SourceFile, call *ast.Node) *sitefix.Result {
	client := prismaClientOf(sourceFile, call.Expression().Expression())
	if client == "" {
		return nil
	}
	if iteration := fixkit.EnclosingIteration(call); iteration != nil && iteration.IsCallback() {
		mapCall, callback := iteration.Node, iteration.Callback
		all := tsx.Parent(mapCall)
		if iteration.Method != "map" || !ast.IsArrowFunction(callback) || callback.Body() != call ||
			len(callback.ModifierNodes()) > 0 || all == nil || !ast.IsCallExpression(all) ||
			fixkit.TextOf(sourceFile, all.Expression()) != "Promise.all" ||
			len(all.Arguments()) != 1 || all.Arguments()[0] != mapCall {
			return nil
		}
		return &sitefix.Result{
			Edits:          []sitefix.Edit{fixkit.ReplaceNode(sourceFile, all.Expression(), client+".$transaction")},
			Note:           transactionNote,
			RequiresReview: true,
		}
	}
	site := findLoopWrite(sourceFile, call)
	if site == nil {
		return nil
	}
	for _, arg := range call.Arguments() {
		if _, ok := readsOnlyNames(arg, site.names, site.locals); !ok {
			return nil
		}
	}
	edits := wrapLoop(sourceFile, site, loopRewrite{
		inner: call, whole: func(items string) string { return "await " + client + ".$transaction(" + items + ");" },
		head: "await " + client + ".$transaction(", tail: ");",
	})
	if edits == nil {
		return nil
	}
	return &sitefix.Result{Edits: edits, Note: transactionNote, RequiresReview: true}
}

func prismaQueryInLoop(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if !isMethodCall(call) {
		return nil
	}
	method := call.Expression().Name().Text()
	if prismaWriteMethods.Has(method) {
		if method == "create" {
			if cm := prismaCreateMany(sourceFile, call); cm != nil {
				return cm
			}
		}
		return prismaWriteTransaction(sourceFile, call)
	}
	if _, ok := prismaModes[method]; ok {
		return prismaLookup(call, input)
	}
	return nil
}
