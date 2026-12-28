package queryloops

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type loopVariableSite struct {
	loop         *ast.Node
	loopVariable string
	locals       *jskit.Set[string]
}

type loopCallSite struct {
	loopVariableSite
	statement *ast.Node
	awaited   *ast.Node
}

type loopLookupSite struct {
	forOfLoopBinding
	statement     *ast.Node
	awaited       *ast.Node
	guarded       bool
	earlierAwaits []*ast.Node
	laterAwaits   []*ast.Node
}

type loopKeySite struct {
	loop      *ast.Node
	statement *ast.Node
	names     *jskit.Set[string]
	locals    *jskit.Set[string]
}

type loopItemKey struct {
	field      string
	property   *ast.Node
	properties *orderedProps
	value      *ast.Node
	perItem    *ast.Node
}

var (
	exitKinds = map[ast.Kind]bool{
		ast.KindContinueStatement: true,
		ast.KindBreakStatement:    true,
		ast.KindReturnStatement:   true,
		ast.KindThrowStatement:    true,
	}
	freshIteratorMethods = jskit.NewSet("entries", "values", "keys")
	findOperatorRe       = jsre.MustCompile(`^[A-Z]\w*$`, "")
	readPrefixRe         = jsre.MustCompile(`^(?:find|count|exists|aggregate|groupBy|get|has)(?!\w*(?:And(?:Update|Delete|Replace|Modify|Remove)|OrCreate))`, "")
	redisGetWriteRe      = jsre.MustCompile(`^get(?:del|set)$`, "i")
	batchWriteRe         = jsre.MustCompile(`Many$`, "")
)

func plainPath(awaited, statement *ast.Node) bool {
	for child := awaited; child != nil && child != statement; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if parent == nil {
			return false
		}
		allowed := ast.IsParenthesizedExpression(parent) ||
			ast.IsVariableDeclaration(parent) ||
			ast.IsVariableDeclarationList(parent) ||
			ast.IsVariableStatement(parent) ||
			ast.IsExpressionStatement(parent) ||
			(ast.IsPropertyAccessExpression(parent) && parent.Expression() == child) ||
			(ast.IsBinaryExpression(parent) &&
				parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
				parent.AsBinaryExpression().Right == child) ||
			(ast.IsCallExpression(parent) && slices.Contains(parent.Arguments(), child))
		if !allowed {
			return false
		}
	}
	return true
}

func forOfLoop(source *ast.SourceFile, loop *ast.Node) *loopVariableSite {
	if !ast.IsForOfStatement(loop) || loop.AsForInOrOfStatement().AwaitModifier != nil || !fixkit.IsPlainReference(loop.AsForInOrOfStatement().Expression) {
		return nil
	}
	parent := tsx.Parent(loop)
	if parent == nil || (!ast.IsBlock(parent) && !ast.IsSourceFile(parent)) || !startsLine(source, loop) {
		return nil
	}
	list := loop.AsForInOrOfStatement().Initializer
	if list == nil || !ast.IsVariableDeclarationList(list) || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	name := list.AsVariableDeclarationList().Declarations.Nodes[0].Name()
	if !ast.IsIdentifier(name) {
		return nil
	}
	locals := localNames(loop.AsForInOrOfStatement().Statement)
	if locals.Has(name.Text()) || someNode(loop.AsForInOrOfStatement().Expression, func(node *ast.Node) bool {
		return ast.IsIdentifier(node) && locals.Has(node.Text())
	}) {
		return nil
	}
	return &loopVariableSite{loop: loop, loopVariable: name.Text(), locals: locals}
}

func loopSite(source *ast.SourceFile, call *ast.Node) *loopCallSite {
	awaited := tsx.Parent(call)
	iteration := fixkit.EnclosingIteration(call)
	if awaited == nil || !ast.IsAwaitExpression(awaited) || iteration == nil || iteration.IsCallback() {
		return nil
	}
	site := forOfLoop(source, iteration.Node)
	if site == nil {
		return nil
	}
	body := site.loop.AsForInOrOfStatement().Statement
	if !ast.IsBlock(body) {
		return nil
	}
	stmts := tsx.Statements(body)
	var statement *ast.Node
	statementIdx := -1
	for i, candidate := range stmts {
		if candidate.Pos() <= call.Pos() && call.End() <= candidate.End() {
			statement = candidate
			statementIdx = i
			break
		}
	}
	if statement == nil || !plainPath(awaited, statement) {
		return nil
	}
	for _, previous := range stmts[:statementIdx] {
		if someNode(previous, func(node *ast.Node) bool { return exitKinds[node.Kind] }) {
			return nil
		}
	}
	otherWork := someNode(body, func(node *ast.Node) bool {
		return (ast.IsAwaitExpression(node) && node != awaited) ||
			ast.IsYieldExpression(node) ||
			(ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil)
	})
	root := receiverRoot(source, call.Expression().Expression())
	sameClient := someNode(body, func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && node != call &&
			ast.IsPropertyAccessExpression(node.Expression()) &&
			receiverRoot(source, node.Expression().Expression()) == root
	})
	if otherWork || root == "" || sameClient {
		return nil
	}
	return &loopCallSite{loopVariableSite: *site, statement: statement, awaited: awaited}
}

func itemSource(sourceFile *ast.SourceFile, expression *ast.Node) (loopItemSource, bool) {
	value := skipParentheses(expression)
	if fixkit.IsPlainReference(value) {
		kind := CollectionKind(sourceFile, value)
		if kind == "" {
			return loopItemSource{}, false
		}
		return loopItemSource{text: fixkit.TextOf(sourceFile, value), kind: kind, fixed: fixedList(value)}, true
	}
	if ast.IsCallExpression(value) && ast.IsPropertyAccessExpression(value.Expression()) &&
		len(value.Arguments()) == 0 && freshIteratorMethods.Has(value.Expression().Name().Text()) &&
		fixkit.IsPlainReference(value.Expression().Expression()) {
		owner := value.Expression().Expression()
		return loopItemSource{
			text:      fixkit.TextOf(sourceFile, value),
			kind:      "iterable",
			method:    value.Expression().Name().Text(),
			owner:     fixkit.TextOf(sourceFile, owner),
			ownerKind: CollectionKind(sourceFile, owner),
			fixed:     fixedList(owner),
		}, true
	}
	if ast.IsBinaryExpression(value) {
		bin := value.AsBinaryExpression()
		if (bin.OperatorToken.Kind == ast.KindQuestionQuestionToken || bin.OperatorToken.Kind == ast.KindBarBarToken) &&
			fixkit.IsPlainReference(bin.Left) &&
			ast.IsArrayLiteralExpression(bin.Right) &&
			len(bin.Right.AsArrayLiteralExpression().Elements.Nodes) == 0 {
			return loopItemSource{text: fixkit.TextOf(sourceFile, value), kind: "iterable"}, true
		}
	}
	return loopItemSource{}, false
}

func forOfBinding(sourceFile *ast.SourceFile, loop *ast.Node) *forOfLoopBinding {
	if !ast.IsForOfStatement(loop) || loop.AsForInOrOfStatement().AwaitModifier != nil {
		return nil
	}
	parent := tsx.Parent(loop)
	if parent == nil || (!ast.IsBlock(parent) && !ast.IsSourceFile(parent)) || !startsLine(sourceFile, loop) {
		return nil
	}
	forOf := loop.AsForInOrOfStatement()
	list := forOf.Initializer
	if list == nil || !ast.IsVariableDeclarationList(list) || len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 {
		return nil
	}
	pattern := list.AsVariableDeclarationList().Declarations.Nodes[0].Name()
	names := bindingNames(pattern)
	src, ok := itemSource(sourceFile, forOf.Expression)
	if !ok {
		return nil
	}
	locals := localNames(forOf.Statement)
	for _, name := range names.Values() {
		if locals.Has(name) {
			return nil
		}
	}
	if someNode(forOf.Expression, func(node *ast.Node) bool { return ast.IsIdentifier(node) && locals.Has(node.Text()) }) {
		return nil
	}
	return &forOfLoopBinding{loop: loop, pattern: pattern, names: names, source: src, locals: locals}
}

func conditionalPath(awaited, statement *ast.Node) bool {
	for child := awaited; child != nil && child != statement; child = tsx.Parent(child) {
		parent := tsx.Parent(child)
		if parent == nil {
			break
		}
		if ast.IsIfStatement(parent) && parent.AsIfStatement().Expression != child {
			return true
		}
		if ast.IsConditionalExpression(parent) && parent.AsConditionalExpression().Condition != child {
			return true
		}
		if ast.IsCaseClause(parent) || ast.IsDefaultClause(parent) {
			return true
		}
		if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == child {
			op := parent.AsBinaryExpression().OperatorToken.Kind
			if op == ast.KindAmpersandAmpersandToken || op == ast.KindBarBarToken || op == ast.KindQuestionQuestionToken {
				return true
			}
		}
	}
	return false
}

func loopLookup(sourceFile *ast.SourceFile, call *ast.Node) *loopLookupSite {
	awaited := tsx.Parent(outerParentheses(call))
	iteration := fixkit.EnclosingIteration(call)
	if awaited == nil || !ast.IsAwaitExpression(awaited) || iteration == nil || iteration.IsCallback() {
		return nil
	}
	binding := forOfBinding(sourceFile, iteration.Node)
	if binding == nil {
		return nil
	}
	body := binding.loop.AsForInOrOfStatement().Statement
	if !ast.IsBlock(body) {
		return nil
	}
	stmts := tsx.Statements(body)
	var statement *ast.Node
	index := -1
	for i, candidate := range stmts {
		if candidate.Pos() <= call.Pos() && call.End() <= candidate.End() {
			statement = candidate
			index = i
			break
		}
	}
	if statement == nil {
		return nil
	}
	for current := tsx.Parent(awaited); current != nil && current != body; current = tsx.Parent(current) {
		if ast.IsTryStatement(current) || ast.IsCatchClause(current) {
			return nil
		}
	}
	guarded := conditionalPath(awaited, statement)
	if !guarded {
		for _, previous := range stmts[:index] {
			if someNode(previous, func(node *ast.Node) bool { return exitKinds[node.Kind] }) {
				guarded = true
				break
			}
		}
	}
	var otherAwaits []*ast.Node
	blocked := someNode(body, func(node *ast.Node) bool {
		if ast.IsYieldExpression(node) || (ast.IsForOfStatement(node) && node.AsForInOrOfStatement().AwaitModifier != nil) {
			return true
		}
		if ast.IsAwaitExpression(node) && node != awaited {
			otherAwaits = append(otherAwaits, node)
		}
		return false
	})
	if blocked {
		return nil
	}
	start := fixkit.Start(sourceFile, awaited)
	var earlier, later []*ast.Node
	for _, aw := range otherAwaits {
		if aw.End() <= start {
			earlier = append(earlier, aw)
		} else {
			later = append(later, aw)
		}
	}
	return &loopLookupSite{
		forOfLoopBinding: *binding,
		statement:        statement,
		awaited:          awaited,
		guarded:          guarded,
		earlierAwaits:    earlier,
		laterAwaits:      later,
	}
}

func (s *loopLookupSite) keySite() loopKeySite {
	return loopKeySite{loop: s.loop, statement: s.statement, names: s.names, locals: s.locals}
}

// inlinedInitializer is the value decl gives identifier when it can stand in its place, or nil.
func inlinedInitializer(decl, identifier *ast.Node, site loopKeySite) *ast.Node {
	if !ast.IsIdentifier(decl.Name()) || decl.Name().Text() != identifier.Text() || decl.Initializer() == nil {
		return nil
	}
	locals := jskit.NewSet[string]()
	for _, n := range site.locals.Values() {
		if n != identifier.Text() {
			locals.Add(n)
		}
	}
	if uses, ok := readsOnlyNames(decl.Initializer(), site.names, locals); ok && uses {
		return decl.Initializer()
	}
	return nil
}

func inlinedLocal(identifier *ast.Node, site loopKeySite) *ast.Node {
	if site.loop == nil || site.statement == nil {
		return nil
	}
	body := site.loop.AsForInOrOfStatement().Statement
	if !ast.IsBlock(body) {
		return nil
	}
	stmts := tsx.Statements(body)
	index := slices.Index(stmts, site.statement)
	if index < 0 {
		return nil
	}
	for _, statement := range stmts[:index] {
		if !ast.IsVariableStatement(statement) {
			continue
		}
		declList := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList()
		if declList.Flags&ast.NodeFlagsConst == 0 {
			continue
		}
		for _, decl := range declList.Declarations.Nodes {
			if inlined := inlinedInitializer(decl, identifier, site); inlined != nil {
				return inlined
			}
		}
	}
	return nil
}

func itemKeyFilter(sourceFile *ast.SourceFile, filter *ast.Node, site loopKeySite) *loopItemKey {
	properties := plainProperties(filter)
	if properties.size() == 0 {
		return nil
	}
	var key *loopItemKey
	for _, field := range properties.keys {
		property := properties.get(field)
		value := propertyValue(property)
		if strings.Contains(fixkit.TextOf(sourceFile, property), "\n") {
			return nil
		}
		uses, ok := readsOnlyNames(value, site.names, site.locals)
		var local *ast.Node
		if !ok && ast.IsIdentifier(value) {
			local = inlinedLocal(value, site)
		}
		if ok && !uses {
			continue
		}
		if (!ok && local == nil) || key != nil || !identifierPatternRe.Test(field) {
			return nil
		}
		operator := ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) && findOperatorRe.Test(value.Expression().Text())
		if ast.IsObjectLiteralExpression(value) || ast.IsArrayLiteralExpression(value) || operator {
			return nil
		}
		perItem := value
		if local != nil {
			perItem = local
		}
		key = &loopItemKey{field: field, property: property, properties: properties, value: value, perItem: perItem}
	}
	return key
}

func itemKeys(sourceFile *ast.SourceFile, site *loopLookupSite, perItem *ast.Node) (string, bool) {
	perItemText := fixkit.TextOf(sourceFile, perItem)
	if site.guarded {
		unsafe := someNode(perItem, func(node *ast.Node) bool {
			return ast.IsCallExpression(node) || ast.IsElementAccessExpression(node) ||
				ast.IsNewExpression(node) || ast.IsTaggedTemplateExpression(node)
		})
		if unsafe {
			return "", false
		}
		var edits []sitefix.Edit
		someNode(perItem, func(node *ast.Node) bool {
			if ast.IsPropertyAccessExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) && node.QuestionDotToken() == nil {
				edits = append(edits, sitefix.Edit{Start: node.Expression().End(), End: fixkit.Start(sourceFile, node.Name()), NewText: "?."})
			}
			return false
		})
		perItemText = textWith(sourceFile, perItem, edits)
	}
	keys := mapItems(sourceFile, site.forOfLoopBinding, perItemText)
	if site.guarded {
		return keys + ".filter((key) => key != null)", true
	}
	return keys, true
}

func isReadMethod(method string) bool {
	return readPrefixRe.Test(method) && !redisGetWriteRe.Test(method)
}

func mayWriteSameRows(sourceFile *ast.SourceFile, awaited *ast.Node, receiverText, prismaRoot string) bool {
	call := skipParentheses(awaited.AsAwaitExpression().Expression)
	if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
		return true
	}
	receiver := call.Expression().Expression()
	if isReadMethod(call.Expression().Name().Text()) {
		return false
	}
	if receiver.Kind == ast.KindThisKeyword || fixkit.TextOf(sourceFile, receiver) == receiverText {
		return true
	}
	return prismaRoot != "" && receiverRoot(sourceFile, receiver) == prismaRoot
}

func distinctKeys(site *loopLookupSite, keyNode *ast.Node) bool {
	value := skipParentheses(keyNode)
	ownId := ast.IsPropertyAccessExpression(value) &&
		value.Name().Text() == "id" &&
		ast.IsIdentifier(value.Expression()) &&
		site.names.Has(value.Expression().Text())
	return site.source.fixed || ownId
}

func loopWorkNote(sourceFile *ast.SourceFile, site *loopLookupSite, receiverText, prismaRoot string, keyNode *ast.Node) ([]string, bool) {
	var earlierWrites []string
	seen := jskit.NewSet[string]()
	for _, awaited := range site.earlierAwaits {
		call := skipParentheses(awaited.AsAwaitExpression().Expression)
		if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(call.Expression()) {
			return nil, false
		}
		receiver := call.Expression().Expression()
		method := call.Expression().Name().Text()
		if receiver.Kind == ast.KindThisKeyword || fixkit.TextOf(sourceFile, receiver) == receiverText {
			return nil, false
		}
		if isReadMethod(method) {
			continue
		}
		if prismaRoot != "" && receiverRoot(sourceFile, receiver) == prismaRoot && !batchWriteRe.Test(method) {
			return nil, false
		}
		exprText := fixkit.TextOf(sourceFile, call.Expression())
		if !seen.Has(exprText) {
			seen.Add(exprText)
			earlierWrites = append(earlierWrites, exprText)
		}
	}
	laterWrites := false
	for _, awaited := range site.laterAwaits {
		if mayWriteSameRows(sourceFile, awaited, receiverText, prismaRoot) {
			laterWrites = true
			break
		}
	}
	if laterWrites && !distinctKeys(site, keyNode) {
		return nil, false
	}
	if len(site.laterAwaits) == 0 && len(earlierWrites) == 0 {
		return nil, true
	}
	checked := ""
	if len(earlierWrites) > 0 {
		checked = " and that " + strings.Join(earlierWrites, ", ") + " cannot change what it reads"
	}
	return []string{"The read now runs once before the loop, so rows the loop itself writes are not seen by later items: check that no two items share a key" + checked + "."}, true
}
