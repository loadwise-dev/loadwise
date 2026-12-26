package shapes

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	scanBatchSize = 100
	scanNote      = "SCAN reads the keyspace over multiple cursor steps. Check that callers tolerate duplicates, unspecified ordering and a changing keyspace. Deduplication alone cannot provide a point-in-time result."
	reorderedNote = "The keys are now read before the synchronous calls that precede them in this statement; none of them should change what the pattern matches."
)

type keysCallParts struct {
	client  string
	pattern *ast.Node
}

type awaitedKeys struct {
	keysCallParts
	awaited *ast.Node
}

type awaitedKeysDecl struct {
	statement *ast.Node
	decl      *ast.Node
	name      string
	call      *ast.Node
}

func keysCallPartsOf(source *ast.SourceFile, call *ast.Node) *keysCallParts {
	if call == nil || !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil
	}
	if strings.ToLower(call.Expression().Name().Text()) != "keys" || len(call.Arguments()) != 1 {
		return nil
	}
	receiver := call.Expression().Expression()
	arg := call.Arguments()[0]
	if !fixkit.IsPlainReference(receiver) || ast.IsSpreadElement(arg) {
		return nil
	}
	return &keysCallParts{client: fixkit.TextOf(source, receiver), pattern: arg}
}

func awaitedKeysDeclOf(statement *ast.Node) *awaitedKeysDecl {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	decls := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(decls) != 1 {
		return nil
	}
	decl := decls[0]
	awaited := decl.Initializer()
	if !ast.IsIdentifier(decl.Name()) || tsx.DeclaredType(decl) != nil || awaited == nil || !ast.IsAwaitExpression(awaited) {
		return nil
	}
	call := awaited.Expression()
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return nil
	}
	if strings.ToLower(call.Expression().Name().Text()) != "keys" || len(call.Arguments()) != 1 {
		return nil
	}
	if !fixkit.IsPlainReference(call.Expression().Expression()) || ast.IsSpreadElement(call.Arguments()[0]) {
		return nil
	}
	return &awaitedKeysDecl{statement: statement, decl: decl, name: decl.Name().Text(), call: call}
}

// keyCollection is the client call that lists the keys, and the variable that collects them with its keyword.
type keyCollection struct {
	parts         keysCallParts
	keys, keyword string
}

func collectLines(source *ast.SourceFile, absFileName string, message string, collection keyCollection) []string {
	parts, keys, keyword := collection.parts, collection.keys, collection.keyword
	typed := ""
	if typedFileRe.Test(absFileName) {
		typed = ": string[]"
	}
	decl := keyword + " " + keys + typed + " = [];"
	patternText := fixkit.TextOf(source, parts.pattern)
	if strings.Contains(message, ".scanStream(") {
		batch, ok := fixkit.FreshName(source, "batch", nil)
		if !ok {
			return nil
		}
		return []string{
			decl,
			"for await (const " + batch + " of " + parts.client + ".scanStream({ match: " + patternText + ", count: " + strconv.Itoa(scanBatchSize) + " })) " + keys + ".push(..." + batch + ");",
		}
	}
	if strings.Contains(message, "(yields one key per step)") {
		key, ok := fixkit.FreshName(source, "key", nil)
		if !ok {
			return nil
		}
		return []string{
			decl,
			"for await (const " + key + " of " + parts.client + ".scanIterator({ MATCH: " + patternText + ", COUNT: " + strconv.Itoa(scanBatchSize) + " })) " + keys + ".push(" + key + ");",
		}
	}
	return nil
}

func skipParensDown(node *ast.Node) *ast.Node {
	return tsx.SkipParentheses(node)
}

func skipParensUp(node *ast.Node) *ast.Node {
	current := node
	for {
		parent := tsx.Parent(current)
		if parent == nil || !ast.IsParenthesizedExpression(parent) {
			return parent
		}
		current = parent
	}
}

func awaitedKeysIn(source *ast.SourceFile, statement *ast.Node, client string) []awaitedKeys {
	var found []awaitedKeys
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) {
			return
		}
		if ast.IsAwaitExpression(node) {
			parts := keysCallPartsOf(source, skipParensDown(node.Expression()))
			if parts != nil && (client == "" || parts.client == client) {
				found = append(found, awaitedKeys{keysCallParts: *parts, awaited: node})
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(statement)
	return found
}

func hasAwaitNoNested(node *ast.Node) bool {
	if ast.IsAwaitExpression(node) {
		return true
	}
	if ast.IsFunctionLike(node) {
		return false
	}
	found := false
	tsx.ForEachChild(node, func(child *ast.Node) {
		if !found && hasAwaitNoNested(child) {
			found = true
		}
	})
	return found
}

func isSynchronousCall(node *ast.Node, isFree freeCheck) bool {
	if !ast.IsCallExpression(node) || !isPure(node.Expression(), isFree) {
		return false
	}
	if hasAwaitNoNested(node) {
		return false
	}
	for _, arg := range node.Arguments() {
		if !isPure(arg, isFree) {
			return false
		}
	}
	return true
}

func keysNames(source *ast.SourceFile, block *ast.Node) map[*ast.Node]string {
	names := make(map[*ast.Node]string)
	number := 1
	for _, sibling := range tsx.Statements(block) {
		for _, entry := range awaitedKeysIn(source, sibling, "") {
			name := "matchedKeys"
			if number > 1 {
				name = "matchedKeys" + strconv.Itoa(number)
			}
			number++
			for fixkit.NameTaken(source, name) {
				name = "matchedKeys" + strconv.Itoa(number)
				number++
			}
			names[entry.awaited] = name
		}
	}
	return names
}

func callsBefore(source *ast.SourceFile, statement *ast.Node, awaited *ast.Node) bool {
	awaitedStart := fixkit.Start(source, awaited)
	found := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found || ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) && node.End() <= awaitedStart {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(statement)
	return found
}

func hoistedKeysFix(input sitefix.Input, awaitedNode *ast.Node, parts keysCallParts) *sitefix.Result {
	source := input.File.Source
	message := input.Finding.Str("message")
	statement := fixkit.EnclosingStatement(awaitedNode)
	if statement == nil || !startsOwnLine(source, statement) {
		return nil
	}
	parent := tsx.Parent(statement)
	if parent == nil || (!ast.IsBlock(parent) && !ast.IsSourceFile(parent)) {
		return nil
	}
	group := awaitedKeysIn(source, statement, parts.client)
	grouped := make(map[*ast.Node]bool, len(group))
	inGroup := false
	for _, entry := range group {
		grouped[entry.awaited] = true
		if entry.awaited == awaitedNode {
			inGroup = true
		}
	}
	if !inGroup {
		return nil
	}
	var isFree freeCheck
	isFree = func(node *ast.Node) bool {
		return grouped[node] || isSynchronousCall(node, isFree)
	}
	for _, entry := range group {
		if !isPure(entry.pattern, nil) {
			return nil
		}
		anchor := hoistAnchor(entry.awaited, isFree)
		if anchor == nil || anchor.statement != statement {
			return nil
		}
	}
	names := keysNames(source, parent)
	var lines []string
	var edits []sitefix.Edit
	for _, entry := range group {
		name, ok := names[entry.awaited]
		if !ok {
			return nil
		}
		collected := collectLines(source, input.File.Absolute, message, keyCollection{entry.keysCallParts, name, "const"})
		if collected == nil {
			return nil
		}
		lines = append(lines, collected...)
		replaced := entry.awaited
		for {
			p := tsx.Parent(replaced)
			if p == nil || !ast.IsParenthesizedExpression(p) {
				break
			}
			replaced = p
		}
		edits = append(edits, fixkit.ReplaceNode(source, replaced, name))
	}
	reordered := false
	for _, entry := range group {
		if callsBefore(source, statement, entry.awaited) {
			reordered = true
			break
		}
	}
	note := scanNote
	if reordered {
		note = reorderedNote + " " + scanNote
	}
	return &sitefix.Result{
		Edits: append([]sitefix.Edit{fixkit.InsertLinesBefore(source, statement, lines)}, edits...),
		Note:  note,
	}
}

func callbackKeysFix(input sitefix.Input, call *ast.Node, parts keysCallParts) *sitefix.Result {
	source := input.File.Source
	text := input.File.Text
	arrow := tsx.Parent(call)
	if arrow == nil || !ast.IsArrowFunction(arrow) || arrow.Body() != call {
		return nil
	}
	keys, ok := fixkit.FreshName(source, "matchedKeys", nil)
	if !ok {
		return nil
	}
	collected := collectLines(source, input.File.Absolute, input.Finding.Str("message"), keyCollection{parts, keys, "const"})
	if collected == nil {
		return nil
	}
	indent := fixkit.IndentationAt(text, fixkit.Start(source, arrow))
	inner := indent + "  "
	lines := make([]string, 0, len(collected)+1)
	for _, line := range collected {
		lines = append(lines, inner+line)
	}
	lines = append(lines, inner+"return "+keys+";")
	body := "{\n" + strings.Join(lines, "\n") + "\n" + indent + "}"
	edits := []sitefix.Edit{fixkit.ReplaceNode(source, call, body)}
	isAsync := arrow.Modifiers() != nil && slices.ContainsFunc(arrow.Modifiers().Nodes, func(mod *ast.Node) bool {
		return mod.Kind == ast.KindAsyncKeyword
	})
	if !isAsync {
		arrowStart := fixkit.Start(source, arrow)
		edits = append(edits, sitefix.Edit{Start: arrowStart, End: arrowStart, NewText: "async "})
	}
	return &sitefix.Result{Edits: edits}
}

func redisKeysFix(input sitefix.Input) *sitefix.Result {
	node := input.Node
	if node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	call := fixkit.CalleeCall(node)
	if call == nil {
		return nil
	}
	parts := keysCallPartsOf(source, call)
	if parts == nil {
		return nil
	}
	statement := fixkit.EnclosingStatement(node)
	var found *awaitedKeysDecl
	if statement != nil {
		found = awaitedKeysDeclOf(statement)
	}
	var res *sitefix.Result
	if found == nil {
		cand := skipParensUp(call)
		if cand != nil && ast.IsAwaitExpression(cand) {
			res = hoistedKeysFix(input, cand, *parts)
		} else {
			res = callbackKeysFix(input, call, *parts)
		}
	} else {
		if found.call != call {
			return nil
		}
		list := found.statement.AsVariableStatement().DeclarationList
		isConst := list.Flags&ast.NodeFlagsConst != 0
		isLet := list.Flags&ast.NodeFlagsLet != 0
		if !isConst && !isLet {
			return nil
		}
		indent := fixkit.IndentationAt(source.Text(), fixkit.Start(source, found.statement))
		keyword := "let"
		if isConst {
			keyword = "const"
		}
		collected := collectLines(source, input.File.Absolute, input.Finding.Str("message"), keyCollection{*parts, found.name, keyword})
		if collected == nil {
			return nil
		}
		res = &sitefix.Result{
			Edits: []sitefix.Edit{
				{
					Start:   fixkit.Start(source, list),
					End:     found.statement.End(),
					NewText: strings.Join(collected, "\n"+indent),
				},
			},
		}
	}
	if res == nil {
		return nil
	}
	res.RequiresReview = true
	if res.Note == "" {
		res.Note = scanNote
	}
	return res
}
