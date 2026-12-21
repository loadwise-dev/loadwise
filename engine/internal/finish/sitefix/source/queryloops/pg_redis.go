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
	redisWriteNote   = "Values are now read once before the loop, so a value the loop itself writes is not seen by a later item that reads the same key."
	redisClusterNote = "On Redis Cluster every key must hash to the same slot (use a {hash tag}), or keep one command per slot."
	deleteBatchSize  = 1000
)

var keyLookupSQLRe = jsre.MustCompile(
	`^(\s*select\s+(\*|[a-z_][a-z0-9_$]*(?:\.[a-z_][a-z0-9_$]*)?(?:\s*,\s*[a-z_][a-z0-9_$]*(?:\.[a-z_][a-z0-9_$]*)?)*)\s+from\s+([a-z_][a-z0-9_$]*(?:\.[a-z_][a-z0-9_$]*)?)\s+where\s+([a-z_][a-z0-9_$]*(?:\.[a-z_][a-z0-9_$]*)?)\s*=\s*)\$1(\s*;?\s*)$`,
	"i",
)

type pgRowsUseInfo struct {
	target *ast.Node
	text   func(lookup string) string
}

func findPgRowsUse(awaited *ast.Node) *pgRowsUseInfo {
	parent := tsx.Parent(awaited)
	if parent != nil && ast.IsVariableDeclaration(parent) && ast.IsObjectBindingPattern(parent.Name()) {
		elems := parent.Name().AsBindingPattern().Elements.Nodes
		if len(elems) != 1 {
			return nil
		}
		elem := elems[0]
		if elem.AsBindingElement().DotDotDotToken != nil || elem.AsBindingElement().Initializer != nil || !ast.IsIdentifier(elem.Name()) {
			return nil
		}
		exportedName := elem.PropertyName()
		if exportedName == nil {
			exportedName = elem.Name()
		}
		if (!ast.IsIdentifier(exportedName) && !ast.IsStringLiteral(exportedName)) || exportedName.Text() != "rows" {
			return nil
		}
		boundName := elem.Name().Text()
		return &pgRowsUseInfo{
			target: parent,
			text:   func(lookup string) string { return boundName + " = " + lookup },
		}
	}
	outer := outerParentheses(awaited)
	access := tsx.Parent(outer)
	if outer != awaited && access != nil && ast.IsPropertyAccessExpression(access) && access.Name().Text() == "rows" {
		return &pgRowsUseInfo{
			target: access,
			text:   func(lookup string) string { return inSlot(access, lookup) },
		}
	}
	return nil
}

func lastDotSegment(qualifiedName string) string {
	idx := strings.LastIndexByte(qualifiedName, '.')
	if idx < 0 {
		return qualifiedName
	}
	return qualifiedName[idx+1:]
}

func pgQueryInLoop(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if !isMethodCall(call) || len(call.Arguments()) != 2 {
		return nil
	}
	query, parameters := call.Arguments()[0], call.Arguments()[1]
	if !singleLineLiteral(sourceFile, query) || !ast.IsArrayLiteralExpression(parameters) {
		return nil
	}
	elems := parameters.AsArrayLiteralExpression().Elements.Nodes
	if len(elems) != 1 || ast.IsSpreadElement(elems[0]) {
		return nil
	}
	m := keyLookupSQLRe.Exec(query.Text())
	if m == nil {
		return nil
	}
	match := m.Groups
	site := loopSite(sourceFile, call)
	if site == nil {
		return nil
	}
	use := findPgRowsUse(site.awaited)
	key := elems[0]
	uses, ok := readsOnly(key, site.loopVariable, site.locals)
	if use == nil || !ok || !uses {
		return nil
	}
	head, projection, table, column, tail := match[1], match[2], match[3], match[4], match[5]
	field := strings.ToLower(lastDotSegment(column))
	projected := projection == "*"
	if !projected {
		for _, name := range strings.Split(projection, ",") {
			if strings.ToLower(lastDotSegment(jskit.Trim(name))) == field {
				projected = true
				break
			}
		}
	}
	keyText := fixkit.TextOf(sourceFile, key)
	keys, okKeys := mapCollection(sourceFile, site.loop.AsForInOrOfStatement().Expression, site.loopVariable, keyText)
	rows := usableName(sourceFile, camelCase(strings.ToLower(lastDotSegment(table))))
	byKey := ""
	if rows != "" {
		byKey = usableName(sourceFile, rows+"By"+capitalized(camelCase(field)))
	}
	if !projected || !okKeys || byKey == "" || rows == "row" {
		return nil
	}
	rawQuery := fixkit.TextOf(sourceFile, query)
	quote := rawQuery[:1]
	batched := quote + head + "ANY($1)" + tail + quote
	groupKey := "String(row." + field + ")"
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			fixkit.InsertLinesBefore(sourceFile, site.loop, []string{
				"const { rows: " + rows + " } = await " + fixkit.TextOf(sourceFile, call.Expression()) + "(" + batched + ", [" + keys + "]);",
				"const " + byKey + " = new Map();",
				"for (const row of " + rows + ") { const group = " + byKey + ".get(" + groupKey + "); if (group) group.push(row); else " + byKey + ".set(" + groupKey + ", [row]); }",
			}),
			fixkit.ReplaceNode(sourceFile, use.target, use.text(byKey+".get(String("+keyText+")) ?? []")),
		},
		Note: "Rows are grouped by String(key) because pg returns bigint and numeric columns as strings; check date or case-insensitive keys.",
	}
}

func redisBatchMethod(message string) string {
	if strings.Contains(message, ".mGet(") {
		return "mGet"
	}
	if strings.Contains(message, ".mget(") {
		return "mget"
	}
	return ""
}

func redisGetInLoop(call *ast.Node, batch string, sourceFile *ast.SourceFile) *sitefix.Result {
	client := call.Expression().Expression()
	args := call.Arguments()
	if len(args) != 1 || ast.IsSpreadElement(args[0]) || !fixkit.IsPlainReference(client) {
		return nil
	}
	site := loopLookup(sourceFile, call)
	if site == nil {
		return nil
	}
	key := args[0]
	uses, ok := readsOnlyNames(key, site.names, site.locals)
	var local *ast.Node
	if !ok && ast.IsIdentifier(key) {
		local = inlinedLocal(key, site.keySite())
	}
	if !((ok && uses) || local != nil) {
		return nil
	}
	perItem := key
	if local != nil {
		perItem = local
	}
	keyList, okKeys := itemKeys(sourceFile, site, perItem)
	clientText := fixkit.TextOf(sourceFile, client)
	workNotes, okNotes := loopWorkNote(sourceFile, site, clientText, "", perItem)
	if !okKeys || !okNotes {
		return nil
	}
	declared := tsx.Parent(site.awaited)
	base := "cached"
	if declared != nil && ast.IsVariableDeclaration(declared) && ast.IsIdentifier(declared.Name()) {
		base = declared.Name().Text()
	}
	keys := usableName(sourceFile, "keys")
	values := ""
	if keys != "" {
		values = usableName(sourceFile, "values")
	}
	byKey := ""
	if values != "" {
		byKey = usableName(sourceFile, base+"ByKey")
	}
	if byKey == "" {
		return nil
	}
	note := redisClusterNote
	if len(workNotes) > 0 {
		note = redisWriteNote + " " + redisClusterNote
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{
			fixkit.InsertLinesBefore(sourceFile, site.loop, []string{
				"const " + keys + " = " + keyList + ";",
				"const " + values + " = " + keys + ".length ? await " + clientText + "." + batch + "(" + keys + ") : [];",
				"const " + byKey + " = new Map(" + keys + ".map((key, index) => [key, " + values + "[index]]" + asConst(sourceFile) + "));",
			}),
			fixkit.ReplaceNode(sourceFile, site.awaited, inSlot(site.awaited, byKey+".get("+fixkit.TextOf(sourceFile, key)+") ?? null")),
		},
		Note: note,
	}
}

type mappedRedisCommands struct {
	mapCall   *ast.Node
	callback  *ast.Node
	all       *ast.Node
	client    string
	parameter string
}

func findMappedRedisCommands(sourceFile *ast.SourceFile, call *ast.Node) *mappedRedisCommands {
	iteration := fixkit.EnclosingIteration(call)
	if iteration == nil || !iteration.IsCallback() {
		return nil
	}
	mapCall, callback := iteration.Node, iteration.Callback
	all := tsx.Parent(mapCall)
	client := call.Expression().Expression()
	if iteration.Method != "map" || !ast.IsArrowFunction(callback) || callback.Body() != call ||
		len(callback.ModifierNodes()) > 0 || len(tsx.Parameters(callback)) != 1 ||
		!ast.IsIdentifier(tsx.Parameters(callback)[0].Name()) || !isMethodCall(mapCall) ||
		!fixkit.IsPlainReference(client) || all == nil || !ast.IsCallExpression(all) ||
		fixkit.TextOf(sourceFile, all.Expression()) != "Promise.all" ||
		len(all.Arguments()) != 1 || all.Arguments()[0] != mapCall {
		return nil
	}
	for _, arg := range call.Arguments() {
		if ast.IsSpreadElement(arg) {
			return nil
		}
	}
	return &mappedRedisCommands{
		mapCall:   mapCall,
		callback:  callback,
		all:       all,
		client:    fixkit.TextOf(sourceFile, client),
		parameter: tsx.Parameters(callback)[0].Name().Text(),
	}
}

func redisDelAll(call *ast.Node, sourceFile *ast.SourceFile) *sitefix.Result {
	mapped := findMappedRedisCommands(sourceFile, call)
	if mapped == nil {
		return nil
	}
	awaited := tsx.Parent(mapped.all)
	if awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	exprStmt := tsx.Parent(awaited)
	if exprStmt == nil || !ast.IsExpressionStatement(exprStmt) {
		return nil
	}
	container := tsx.Parent(exprStmt)
	if container == nil || (!ast.IsBlock(container) && !ast.IsSourceFile(container)) {
		return nil
	}
	if len(call.Arguments()) != 1 {
		return nil
	}
	key := call.Arguments()[0]
	collection := fixkit.TextOf(sourceFile, mapped.mapCall.Expression().Expression())
	keyText := fixkit.TextOf(sourceFile, key)
	list := collection + ".map((" + mapped.parameter + ") => " + keyText + ")"
	if keyText == mapped.parameter {
		list = collection
	}
	offset := usableName(sourceFile, "deleteOffset")
	keys := usableName(sourceFile, "keysToDelete")
	if offset == "" || keys == "" {
		return nil
	}
	batch := strconv.Itoa(deleteBatchSize)
	replacement := "const " + keys + " = " + list + ";\n" +
		indentationOf(sourceFile, exprStmt) +
		"for (let " + offset + " = 0; " + offset + " < " + keys + ".length; " + offset + " += " + batch + ") await " + mapped.client + ".del(..." + keys + ".slice(" + offset + ", " + offset + " + " + batch + "));"
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(sourceFile, exprStmt, replacement)},
		Note:  redisClusterNote,
	}
}

func redisSetPipeline(sourceFile *ast.SourceFile, call *ast.Node) *sitefix.Result {
	mapped := findMappedRedisCommands(sourceFile, call)
	args := call.Arguments()
	if mapped == nil || len(args) < 2 {
		return nil
	}
	collection := fixkit.TextOf(sourceFile, mapped.mapCall.Expression().Expression())
	quote := "'"
	argTexts := make([]string, len(args))
	foundQuote := false
	for i, arg := range args {
		argTexts[i] = fixkit.TextOf(sourceFile, arg)
		if !foundQuote && ast.IsStringLiteral(arg) && len(argTexts[i]) > 0 {
			quote = argTexts[i][:1]
			foundQuote = true
		}
	}
	command := "[" + quote + "set" + quote + ", " + strings.Join(argTexts, ", ") + "]"
	replies := "(replies ?? []).map(([error, reply]) => { if (error) throw error; return reply; })"
	pipeline := mapped.client + ".pipeline(" + collection + ".map((" + mapped.parameter + ") => " + command + ")).exec().then((replies) => " + replies + ")"
	return &sitefix.Result{
		Edits: []sitefix.Edit{fixkit.ReplaceNode(sourceFile, mapped.all, pipeline)},
		Note:  "A pipeline sends every command in one round trip; it resolves to unknown[] replies, so retype any use of the result.",
	}
}

func redisCommandInLoop(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	sourceFile := input.File.Source
	call := fixkit.CalleeCall(input.Node)
	if !isMethodCall(call) {
		return nil
	}
	command := call.Expression().Name().Text()
	message := findingString(input.Finding, "message")
	batch := redisBatchMethod(message)
	if command == "get" && batch != "" {
		return redisGetInLoop(call, batch, sourceFile)
	}
	if command == "del" && strings.Contains(message, ".del(...keys)") {
		return redisDelAll(call, sourceFile)
	}
	if command == "set" && strings.Contains(message, ".pipeline()") {
		return redisSetPipeline(sourceFile, call)
	}
	return nil
}
