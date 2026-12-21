package queryloops

import (
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	emptyKeysNote    = "The query is skipped when there are no keys, since older Drizzle versions reject an empty list."
	mongooseNote     = "Documents are matched by String(key), so ObjectId and string keys meet; check keys of other types, and that the projection or `lean()` still returns the key field."
	sequelizeKeyNote = "Rows are matched through a Map, so the key must be a string or number of the same type the column comes back as (BIGINT and DECIMAL columns often come back as strings)."
)

var (
	modelSuffixRe            = jsre.MustCompile(`Model$`, "")
	drizzleRelationalModes   = map[string]string{"findFirst": "one", "findMany": "list"}
	drizzleRelationalOneOpts = jskit.NewSet("with")
	drizzleRelationalLstOpts = jskit.NewSet("with", "orderBy")
	mongooseModes            = map[string]string{"findOne": "one", "findById": "one", "find": "list"}
	mongooseChained          = jskit.NewSet("lean", "exec")
	sequelizeModes           = map[string]string{"findOne": "one", "findAll": "list"}
	sequelizeOneOpts         = jskit.NewSet("include", "raw", "paranoid")
	sequelizeListOpts        = jskit.NewSet("include", "raw", "paranoid", "order")

	sendProviders = []sendProvider{
		{
			label:       "firebase-admin messaging",
			method:      "send",
			batchMethod: "sendEach",
			batchSize:   500,
			note:        "Messages now go out through sendEach in batches of 500, which resolves with a per-message BatchResponse instead of rejecting: a bad token no longer throws or stops the remaining sends, so check `failureCount` if failures matter.",
		},
		{
			label:       "@sendgrid/mail",
			method:      "send",
			batchMethod: "send",
			batchSize:   1000,
			note:        "An array is sent as concurrent requests, up to 1000 at a time: messages no longer go out one after another, and one failing message rejects the call while the others in its batch may still be sent.",
		},
		{
			label:   "expo-server-sdk",
			method:  "sendPushNotificationsAsync",
			chunked: true,
			note:    "Messages now go out in Expo chunks of up to 100 per request: a failed request loses its whole chunk and stops later chunks, and per-message errors still come back only as tickets.",
		},
	}
)

type importedNameInfo struct {
	name  string
	edits []sitefix.Edit
}

type eqConditionInfo struct {
	call     *ast.Node
	column   *ast.Node
	table    string
	field    string
	value    *ast.Node
	bindings *ast.Node
}

type drizzleQuery struct {
	mode      string
	database  *ast.Node
	condition *eqConditionInfo
	renames   []sitefix.Edit
}

type sendProvider struct {
	label       string
	method      string
	batchMethod string
	batchSize   int
	chunked     bool
	note        string
}

func namedImportsOf(declaration *ast.Node) *ast.Node {
	imp := declaration.AsImportDeclaration()
	if imp.ImportClause == nil {
		return nil
	}
	clause := imp.ImportClause.AsImportClause()
	if clause.IsTypeOnly() || clause.NamedBindings == nil || !ast.IsNamedImports(clause.NamedBindings) {
		return nil
	}
	return clause.NamedBindings
}

func importedElementOf(bindings *ast.Node, exported string) *ast.Node {
	for _, elem := range bindings.AsNamedImports().Elements.Nodes {
		spec := elem.AsImportSpecifier()
		name := spec.Name().Text()
		if spec.PropertyName != nil {
			name = spec.PropertyName.Text()
		}
		if name == exported {
			return elem
		}
	}
	return nil
}

func importedName(sourceFile *ast.SourceFile, bindings *ast.Node, exported string) *importedNameInfo {
	if existing := importedElementOf(bindings, exported); existing != nil {
		if existing.AsImportSpecifier().IsTypeOnly {
			return nil
		}
		return &importedNameInfo{name: existing.Name().Text()}
	}
	elems := bindings.AsNamedImports().Elements.Nodes
	if name, ok := fixkit.FreshName(sourceFile, exported, nil); !ok || name != exported || len(elems) == 0 {
		return nil
	}
	last := elems[len(elems)-1]
	return &importedNameInfo{name: exported, edits: []sitefix.Edit{{Start: last.End(), End: last.End(), NewText: ", " + exported}}}
}

func argumentKey(value *ast.Node, site *loopLookupSite, field string) *loopItemKey {
	uses, ok := readsOnlyNames(value, site.names, site.locals)
	var local *ast.Node
	if !ok && ast.IsIdentifier(value) {
		local = inlinedLocal(value, site.keySite())
	}
	if local == nil && !(ok && uses) {
		return nil
	}
	perItem := value
	if local != nil {
		perItem = local
	}
	return &loopItemKey{field: field, value: value, perItem: perItem}
}

func getModelNames(name string) repositoryNames {
	base := modelSuffixRe.Replace(name, func(*jsre.Match) string { return "" })
	if base == "" {
		return repositoryNames{rowsBase: "rows", rowName: "row"}
	}
	lowered := strings.ToLower(base[:1]) + base[1:]
	if strings.HasSuffix(lowered, "s") {
		return repositoryNames{rowsBase: lowered, rowName: "row"}
	}
	if isKeywordOrToken(lowered) {
		return repositoryNames{rowsBase: plural(lowered), rowName: "row"}
	}
	return repositoryNames{rowsBase: plural(lowered), rowName: lowered}
}

func usesLocal(node *ast.Node, site *loopLookupSite) bool {
	return someNode(node, func(inner *ast.Node) bool {
		return ast.IsIdentifier(inner) && site.locals.Has(inner.Text())
	})
}

func chainTop(node *ast.Node) *ast.Node {
	current := node
	if parent := tsx.Parent(current); parent != nil && ast.IsPropertyAccessExpression(parent) && parent.Name() == current {
		current = parent
	}
	for {
		parent := tsx.Parent(current)
		if parent == nil {
			break
		}
		continues := (ast.IsPropertyAccessExpression(parent) && parent.Expression() == current) ||
			(ast.IsCallExpression(parent) && parent.Expression() == current)
		if !continues {
			break
		}
		current = parent
	}
	if ast.IsCallExpression(current) {
		return current
	}
	return nil
}

func eqCondition(expression *ast.Node, sourceFile *ast.SourceFile) *eqConditionInfo {
	if !ast.IsCallExpression(expression) || !ast.IsIdentifier(expression.Expression()) || len(expression.Arguments()) != 2 {
		return nil
	}
	column, value := expression.Arguments()[0], expression.Arguments()[1]
	if !ast.IsPropertyAccessExpression(column) || !ast.IsIdentifier(column.Expression()) {
		return nil
	}
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		bindings := namedImportsOf(stmt)
		if bindings == nil {
			continue
		}
		elem := importedElementOf(bindings, "eq")
		if elem != nil && !elem.AsImportSpecifier().IsTypeOnly && elem.Name().Text() == expression.Expression().Text() {
			return &eqConditionInfo{
				call:     expression,
				column:   column,
				table:    column.Expression().Text(),
				field:    column.Name().Text(),
				value:    value,
				bindings: bindings,
			}
		}
	}
	return nil
}

func drizzleSelect(top *ast.Node, sourceFile *ast.SourceFile) *drizzleQuery {
	where := top.Expression()
	if !ast.IsPropertyAccessExpression(where) || where.Name().Text() != "where" || len(top.Arguments()) != 1 {
		return nil
	}
	from := where.Expression()
	if !ast.IsCallExpression(from) || !ast.IsPropertyAccessExpression(from.Expression()) ||
		from.Expression().Name().Text() != "from" || len(from.Arguments()) != 1 {
		return nil
	}
	sel := from.Expression().Expression()
	if !ast.IsCallExpression(sel) || len(sel.Arguments()) != 0 ||
		!ast.IsPropertyAccessExpression(sel.Expression()) || sel.Expression().Name().Text() != "select" ||
		!fixkit.IsPlainReference(sel.Expression().Expression()) {
		return nil
	}
	cond := eqCondition(top.Arguments()[0], sourceFile)
	if cond == nil || fixkit.TextOf(sourceFile, from.Arguments()[0]) != cond.table {
		return nil
	}
	return &drizzleQuery{mode: "list", database: sel.Expression().Expression(), condition: cond}
}

func drizzleRelational(top *ast.Node, sourceFile *ast.SourceFile, site *loopLookupSite) *drizzleQuery {
	access := top.Expression()
	if !ast.IsPropertyAccessExpression(access) || len(top.Arguments()) != 1 {
		return nil
	}
	mode, ok := drizzleRelationalModes[access.Name().Text()]
	if !ok || !fixkit.IsPlainReference(access.Expression()) {
		return nil
	}
	options := plainProperties(top.Arguments()[0])
	where := options.get("where")
	if options == nil || where == nil || !ast.IsPropertyAssignment(where) {
		return nil
	}
	cond := eqCondition(where.Initializer(), sourceFile)
	allowed := drizzleRelationalOneOpts
	if mode == "list" {
		allowed = drizzleRelationalLstOpts
	}
	if cond == nil || invariantOptions(sourceFile, options, site.keySite(), allowed) == nil {
		return nil
	}
	var renames []sitefix.Edit
	if mode == "one" {
		renames = append(renames, sitefix.Edit{Start: fixkit.Start(sourceFile, access.Name()), End: access.Name().End(), NewText: "findMany"})
	}
	return &drizzleQuery{mode: mode, database: access.Expression(), condition: cond, renames: renames}
}

func drizzleQueryInLoop(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	top := chainTop(input.Node)
	if top == nil {
		return nil
	}
	site := loopLookup(sourceFile, top)
	if site == nil {
		return nil
	}
	query := drizzleSelect(top, sourceFile)
	if query == nil {
		query = drizzleRelational(top, sourceFile, site)
	}
	if query == nil || usesLocal(query.database, site) || site.locals.Has(query.condition.table) {
		return nil
	}
	cond := query.condition
	key := argumentKey(cond.value, site, cond.field)
	if key == nil {
		return nil
	}
	keys, okKeys := itemKeys(sourceFile, site, key.perItem)
	if !okKeys {
		return nil
	}
	inArray := importedName(sourceFile, cond.bindings, "inArray")
	if inArray == nil {
		return nil
	}
	dbText := fixkit.TextOf(sourceFile, query.database)
	root := strings.SplitN(dbText, ".", 2)[0]
	for _, aw := range site.earlierAwaits {
		if mentions(fixkit.TextOf(sourceFile, aw), root) {
			return nil
		}
	}
	for _, aw := range site.laterAwaits {
		if mentions(fixkit.TextOf(sourceFile, aw), root) {
			return nil
		}
	}
	workNotes, okNotes := loopWorkNote(sourceFile, site, dbText, "", key.perItem)
	if !okNotes {
		return nil
	}
	singular := trailingSRe.Replace(cond.table, func(*jsre.Match) string { return "" })
	rowName := "row"
	if !isKeywordOrToken(singular) {
		rowName = singular
	}
	keysName := usableName(sourceFile, singular+capitalized(plural(cond.field)))
	if keysName == "" {
		return nil
	}
	batched := inArray.name + "(" + fixkit.TextOf(sourceFile, cond.column) + ", " + keysName + ")"
	edits := append(query.renames, fixkit.ReplaceNode(sourceFile, cond.call, batched))
	fetchText := textWith(sourceFile, top, edits)
	cfg := lookupRewrite{
		site:       site,
		sourceFile: sourceFile,
		rowsBase:   singular + "Rows",
		rowName:    rowName,
		field:      cond.field,
		keyValue:   key.value,
		setup:      []string{"const " + keysName + " = " + keys + ";"},
		fetched:    keysName + ".length ? await " + fetchText + " : []",
	}
	var fix *sitefix.Result
	if query.mode == "list" {
		cfg.note = joinNotes(append([]string{groupedKeyNote, emptyKeysNote}, workNotes...))
		fix = groupedLookup(cfg)
	} else {
		dupNote := ""
		if cond.field != "id" {
			dupNote = duplicateKeyNote
		}
		cfg.note = joinNotes(append([]string{mapKeyNote, dupNote, emptyKeysNote}, workNotes...))
		fix = keyedLookup(cfg, "undefined", isPrimaryKeyField(cond.field))
	}
	if fix == nil {
		return nil
	}
	fix.Edits = append(fix.Edits, inArray.edits...)
	return fix
}

func mongooseCall(node *ast.Node) (outer, inner, innerAccess *ast.Node) {
	outer = fixkit.CalleeCall(node)
	if !isMethodCall(outer) {
		return nil, nil, nil
	}
	inner = outer
	innerAccess = outer.Expression()
	if mongooseChained.Has(outer.Expression().Name().Text()) && len(outer.Arguments()) == 0 {
		chained := outer.Expression().Expression()
		if !isMethodCall(chained) {
			return nil, nil, nil
		}
		inner = chained
		innerAccess = chained.Expression()
	}
	return outer, inner, innerAccess
}

func mongooseLookup(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	outer, inner, innerAccess := mongooseCall(input.Node)
	if outer == nil {
		return nil
	}
	method := innerAccess.Name().Text()
	model := innerAccess.Expression()
	mode, okMode := mongooseModes[method]
	if !okMode || len(inner.Arguments()) != 1 || !fixkit.IsPlainReference(model) {
		return nil
	}
	site := loopLookup(sourceFile, outer)
	if site == nil || usesLocal(model, site) {
		return nil
	}
	arg := inner.Arguments()[0]
	var key *loopItemKey
	if method == "findById" {
		key = argumentKey(arg, site, "_id")
	} else {
		key = itemKeyFilter(sourceFile, arg, site.keySite())
	}
	if key == nil {
		return nil
	}
	keys, okKeys := itemKeys(sourceFile, site, key.perItem)
	if !okKeys {
		return nil
	}
	modelText := fixkit.TextOf(sourceFile, model)
	workNotes, okNotes := loopWorkNote(sourceFile, site, modelText, "", key.perItem)
	if !okNotes {
		return nil
	}
	filter := "{ _id: { $in: " + keys + " } }"
	if key.properties != nil {
		filter = whereWith(sourceFile, key, "{ $in: "+keys+" }")
	}
	edits := []sitefix.Edit{fixkit.ReplaceNode(sourceFile, arg, filter)}
	if method != "find" {
		edits = append(edits, sitefix.Edit{Start: fixkit.Start(sourceFile, innerAccess.Name()), End: innerAccess.Name().End(), NewText: "find"})
	}
	names := getModelNames(lastDotSegment(modelText))
	cfg := lookupRewrite{
		site:       site,
		sourceFile: sourceFile,
		rowsBase:   names.rowsBase,
		rowName:    names.rowName,
		field:      key.field,
		keyValue:   key.value,
		fetchLine:  textWith(sourceFile, outer, edits),
		keyOf:      func(text string) string { return "String(" + text + ")" },
	}
	nullNote := ""
	if !ownIdKey(key.value) && key.field != "_id" {
		nullNote = nullKeyNote
	}
	var fix *sitefix.Result
	if mode == "list" {
		cfg.note = joinNotes(append([]string{mongooseNote, nullNote}, workNotes...))
		fix = groupedLookup(cfg)
	} else {
		dupNote := ""
		if key.field != "_id" {
			dupNote = duplicateKeyNote
		}
		cfg.note = joinNotes(append([]string{mongooseNote, dupNote, nullNote}, workNotes...))
		fix = keyedLookup(cfg, "null", isPrimaryKeyField(key.field))
	}
	if fix == nil {
		return nil
	}
	fix.RequiresReview = true
	return fix
}

func sequelizeOp(sourceFile *ast.SourceFile) *importedNameInfo {
	for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(stmt) {
			continue
		}
		spec := stmt.AsImportDeclaration().ModuleSpecifier
		if !ast.IsStringLiteral(spec) || spec.Text() != "sequelize" {
			continue
		}
		if bindings := namedImportsOf(stmt); bindings != nil {
			return importedName(sourceFile, bindings, "Op")
		}
	}
	return nil
}

func sequelizeLookup(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if !isMethodCall(call) || len(call.Arguments()) != 1 {
		return nil
	}
	mode, okMode := sequelizeModes[call.Expression().Name().Text()]
	model := call.Expression().Expression()
	if !okMode || !fixkit.IsPlainReference(model) {
		return nil
	}
	site := loopLookup(sourceFile, call)
	if site == nil || usesLocal(model, site) {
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
	allowed := sequelizeOneOpts
	if mode == "list" {
		allowed = sequelizeListOpts
	}
	others := invariantOptions(sourceFile, options, site.keySite(), allowed)
	if others == nil {
		return nil
	}
	keys, okKeys := itemKeys(sourceFile, site, key.perItem)
	if !okKeys {
		return nil
	}
	operator := sequelizeOp(sourceFile)
	if operator == nil {
		return nil
	}
	modelText := fixkit.TextOf(sourceFile, model)
	workNotes, okNotes := loopWorkNote(sourceFile, site, modelText, "", key.perItem)
	if !okNotes {
		return nil
	}
	condition := whereWith(sourceFile, key, "{ ["+operator.name+".in]: "+keys+" }")
	names := getModelNames(lastDotSegment(modelText))
	cfg := lookupRewrite{
		site:       site,
		sourceFile: sourceFile,
		rowsBase:   names.rowsBase,
		rowName:    names.rowName,
		field:      key.field,
		keyValue:   key.value,
		fetchLine:  modelText + ".findAll({ " + strings.Join(append([]string{"where: " + condition}, others.values()...), ", ") + " })",
	}
	nullNote := ""
	if !ownIdKey(key.value) {
		nullNote = nullKeyNote
	}
	var fix *sitefix.Result
	if mode == "list" {
		cfg.note = joinNotes(append([]string{groupedKeyNote, nullNote}, workNotes...))
		fix = groupedLookup(cfg)
	} else {
		dupNote := ""
		if key.field != "id" {
			dupNote = duplicateKeyNote
		}
		cfg.note = joinNotes(append([]string{sequelizeKeyNote, dupNote, nullNote}, workNotes...))
		fix = keyedLookup(cfg, "null", isPrimaryKeyField(key.field))
	}
	if fix == nil {
		return nil
	}
	fix.Edits = append(fix.Edits, operator.edits...)
	return fix
}

func ormQueryInLoop(input sitefix.Input) *sitefix.Result {
	message := findingString(input.Finding, "message")
	if strings.HasPrefix(message, "Mongoose ") {
		return mongooseLookup(input)
	}
	if strings.HasPrefix(message, "Sequelize.") {
		return sequelizeLookup(input)
	}
	return typeormQueryInLoop(input)
}

func plainSender(receiver *ast.Node) bool {
	if fixkit.IsPlainReference(receiver) {
		return true
	}
	return ast.IsCallExpression(receiver) && len(receiver.Arguments()) == 0 && fixkit.IsPlainReference(receiver.Expression())
}

func sentMessage(call *ast.Node, provider sendProvider) *ast.Node {
	args := call.Arguments()
	if len(args) != 1 {
		return nil
	}
	arg := args[0]
	if !provider.chunked {
		if ast.IsObjectLiteralExpression(arg) {
			return arg
		}
		return nil
	}
	if !ast.IsArrayLiteralExpression(arg) {
		return nil
	}
	elems := arg.AsArrayLiteralExpression().Elements.Nodes
	if len(elems) == 1 && ast.IsObjectLiteralExpression(elems[0]) {
		return elems[0]
	}
	return nil
}

func sendLoop(sourceFile *ast.SourceFile, call *ast.Node) *forOfLoopBinding {
	awaited := tsx.Parent(call)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	statement := tsx.Parent(awaited)
	if statement == nil || !ast.IsExpressionStatement(statement) {
		return nil
	}
	body := statement
	if parent := tsx.Parent(statement); parent != nil && ast.IsBlock(parent) && len(tsx.Statements(parent)) == 1 {
		body = parent
	}
	loop := tsx.Parent(body)
	if loop != nil && ast.IsForOfStatement(loop) && loop.AsForInOrOfStatement().Statement == body {
		return forOfBinding(sourceFile, loop)
	}
	return nil
}

func notificationSendInLoop(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	message := findingString(input.Finding, "message")
	var provider *sendProvider
	for i := range sendProviders {
		if strings.Contains(message, "one "+sendProviders[i].label+" message per item, so") {
			provider = &sendProviders[i]
			break
		}
	}
	if provider == nil {
		return nil
	}
	call := fixkit.CalleeCall(input.Node)
	if !isMethodCall(call) || call.Expression().Name().Text() != provider.method {
		return nil
	}
	receiver := call.Expression().Expression()
	payload := sentMessage(call, *provider)
	if payload == nil || !plainSender(receiver) {
		return nil
	}
	binding := sendLoop(sourceFile, call)
	if binding == nil {
		return nil
	}
	sourceText := sourceFile.Text()
	loopStart := fixkit.Start(sourceFile, binding.loop)
	payloadStart := fixkit.Start(sourceFile, payload)
	if fixkit.HasCommentBetween(sourceText, loopStart, payloadStart) || fixkit.HasCommentBetween(sourceText, payload.End(), binding.loop.End()) {
		return nil
	}
	recvUses, recvOk := readsOnlyNames(receiver, binding.names, binding.locals)
	_, payOk := readsOnlyNames(payload, binding.names, binding.locals)
	if !recvOk || recvUses || !payOk {
		return nil
	}
	sender := fixkit.TextOf(sourceFile, receiver)
	indentation := indentationOf(sourceFile, binding.loop)
	step := indentationStep(sourceFile, binding.loop)
	payloadText := fixkit.TextOf(sourceFile, payload)
	var lines []string
	if provider.chunked {
		chunk := usableName(sourceFile, "chunk")
		if chunk == "" {
			return nil
		}
		lines = []string{
			"for (const " + chunk + " of " + sender + ".chunkPushNotifications(" + mapItems(sourceFile, *binding, payloadText) + ")) {",
			step + "await " + sender + "." + provider.method + "(" + chunk + ");",
			"}",
		}
	} else {
		if binding.source.kind != "array" || binding.source.method != "" {
			return nil
		}
		start := usableName(sourceFile, "start")
		if start == "" {
			return nil
		}
		items := binding.source.text
		batchSize := strconv.Itoa(provider.batchSize)
		slice := items + ".slice(" + start + ", " + start + " + " + batchSize + ")"
		sliceBinding := *binding
		sliceBinding.source.text = slice
		batch := mapItems(sourceFile, sliceBinding, payloadText)
		lines = []string{
			"for (let " + start + " = 0; " + start + " < " + items + ".length; " + start + " += " + batchSize + ") {",
			step + "await " + sender + "." + provider.batchMethod + "(" + batch + ");",
			"}",
		}
	}
	for i := 1; i < len(lines); i++ {
		lines[i] = indentation + lines[i]
	}
	return &sitefix.Result{
		Edits:          []sitefix.Edit{fixkit.ReplaceNode(sourceFile, binding.loop, strings.Join(lines, "\n"))},
		Note:           provider.note,
		RequiresReview: true,
	}
}
