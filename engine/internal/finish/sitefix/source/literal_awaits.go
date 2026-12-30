package source

// Fixes serial-awaits-in-literal, with the hoisting it needs and the AST helpers (looksLikeWrite).

import (
	"slices"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const (
	literalLineWidth    = 100
	startedTogetherNote = "Promise.all starts later calls even if the first one fails. Check shared connection or transaction state, side effects, and concurrency limits before applying."
)

var (
	crlfRe           = jsre.MustCompile(`\r?\n`, "")
	indentStepRe     = jsre.MustCompile(`^( +)(?=[^ *\r\n])`, "gm")
	identifierNameRe = jsre.MustCompile(`^[A-Za-z_$][\w$]*$`, "")
	shorthandGapRe   = jsre.MustCompile(`^\s*:\s*$`, "")
	blankLineStartRe = jsre.MustCompile(`^[ \t]*\r?(?:\n|$)`, "")
	wordSplitRe      = jsre.MustCompile(`(?=[A-Z])|_`, "")
	unbindableNames  = jskit.NewSet(
		"arguments", "eval", "await", "yield", "let", "static", "implements", "interface",
		"package", "private", "protected", "public", "undefined", "Promise",
	)
	writeVerbs = jskit.NewSet(
		"create", "insert", "save", "update", "upsert", "delete", "del", "remove", "destroy",
		"set", "put", "post", "patch", "write", "send", "increment", "decrement", "incr", "decr",
		"push", "publish", "emit", "add", "lock", "reset", "clear", "mark", "persist", "execute",
		"exec", "run", "refresh", "sync", "upload", "enqueue", "claim", "seed", "hset", "hdel",
		"hincrby", "sadd", "srem", "zadd", "zrem", "lpush", "rpush", "expire", "setex", "mset", "unlink",
	)
	joiningWords = jskit.NewSet("or", "and")
)

type literalSlot struct {
	node  *ast.Node
	value *ast.Node
	key   string
}

type hoistSlot struct {
	literalSlot
	awaited    *ast.Node
	hasChecked bool
	unhoist    bool
	name       string
	shorthand  bool
}

type hoistAnchorResult struct {
	statement *ast.Node
	arrow     *ast.Node
}

type promiseAllLayout struct {
	unit          string
	indentation   string
	forceBreak    bool
	trailingComma bool
}

func allLiteralPure(source *ast.SourceFile, nodes []*ast.Node) bool {
	for _, node := range nodes {
		if !isLiteralPure(source, node) {
			return false
		}
	}
	return true
}

func isLiteralPure(source *ast.SourceFile, node *ast.Node) bool {
	if node == nil {
		return true
	}
	switch node.Kind {
	case ast.KindIdentifier, ast.KindThisKeyword, ast.KindRegularExpressionLiteral,
		ast.KindTrueKeyword, ast.KindFalseKeyword, ast.KindNullKeyword, ast.KindSuperKeyword:
		return true
	}
	if ast.IsLiteralExpression(node) || ast.IsFunctionLike(node) {
		return true
	}
	if ast.IsParenthesizedExpression(node) || ast.IsNonNullExpression(node) || ast.IsAsExpression(node) ||
		ast.IsSatisfiesExpression(node) || ast.IsTypeAssertion(node) || ast.IsPropertyAccessExpression(node) ||
		ast.IsTypeOfExpression(node) || ast.IsSpreadElement(node) || ast.IsSpreadAssignment(node) {
		return isLiteralPure(source, node.Expression())
	}
	if ast.IsElementAccessExpression(node) {
		ea := node.AsElementAccessExpression()
		return isLiteralPure(source, ea.Expression) && isLiteralPure(source, ea.ArgumentExpression)
	}
	if ast.IsTemplateExpression(node) {
		for _, span := range node.AsTemplateExpression().TemplateSpans.Nodes {
			if !isLiteralPure(source, span.AsTemplateSpan().Expression) {
				return false
			}
		}
		return true
	}
	if ast.IsPrefixUnaryExpression(node) {
		op := node.AsPrefixUnaryExpression().Operator
		return op != ast.KindPlusPlusToken && op != ast.KindMinusMinusToken && isLiteralPure(source, node.AsPrefixUnaryExpression().Operand)
	}
	if ast.IsBinaryExpression(node) {
		bin := node.AsBinaryExpression()
		op := bin.OperatorToken.Kind
		if op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment {
			return false
		}
		return isLiteralPure(source, bin.Left) && isLiteralPure(source, bin.Right)
	}
	if ast.IsConditionalExpression(node) {
		c := node.AsConditionalExpression()
		return isLiteralPure(source, c.Condition) && isLiteralPure(source, c.WhenTrue) && isLiteralPure(source, c.WhenFalse)
	}
	if ast.IsArrayLiteralExpression(node) {
		for _, child := range node.AsArrayLiteralExpression().Elements.Nodes {
			if !isLiteralPure(source, child) {
				return false
			}
		}
		return true
	}
	if ast.IsObjectLiteralExpression(node) {
		for _, child := range node.AsObjectLiteralExpression().Properties.Nodes {
			if !isLiteralPure(source, child) {
				return false
			}
		}
		return true
	}
	if ast.IsPropertyAssignment(node) {
		return !ast.IsComputedPropertyName(node.Name()) && isLiteralPure(source, node.Initializer())
	}
	if ast.IsShorthandPropertyAssignment(node) || ast.IsMethodDeclaration(node) {
		return true
	}
	if ast.IsNewExpression(node) {
		args := node.Arguments()
		if nodeText(source, node.Expression()) == "Date" && len(args) > 0 {
			return allLiteralPure(source, args)
		}
	}
	return false
}

func isSequentialBinaryOp(kind ast.Kind) bool {
	switch kind {
	case ast.KindAmpersandAmpersandToken, ast.KindBarBarToken, ast.KindQuestionQuestionToken,
		ast.KindQuestionQuestionEqualsToken, ast.KindAmpersandAmpersandEqualsToken, ast.KindBarBarEqualsToken:
		return true
	}
	return false
}

func isTransparentHoistKind(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindParenthesizedExpression, ast.KindAsExpression, ast.KindNonNullExpression,
		ast.KindSatisfiesExpression, ast.KindTypeAssertionExpression, ast.KindAwaitExpression,
		ast.KindSpreadElement, ast.KindSpreadAssignment, ast.KindPropertyAssignment,
		ast.KindVariableDeclaration, ast.KindVariableStatement, ast.KindReturnStatement,
		ast.KindExpressionStatement, ast.KindThrowStatement:
		return true
	}
	return false
}

func reachesChildPurely(source *ast.SourceFile, parent *ast.Node, child *ast.Node) bool {
	if isTransparentHoistKind(parent) {
		return true
	}
	beforePure := func(list []*ast.Node) bool {
		idx := slices.Index(list, child)
		if idx < 0 {
			idx = 0
		}
		for _, earlier := range list[:idx] {
			if !isLiteralPure(source, earlier) {
				return false
			}
		}
		return true
	}
	switch {
	case ast.IsVariableDeclarationList(parent):
		decls := parent.AsVariableDeclarationList().Declarations.Nodes
		return len(decls) > 0 && decls[0] == child
	case ast.IsObjectLiteralExpression(parent):
		return beforePure(parent.AsObjectLiteralExpression().Properties.Nodes)
	case ast.IsArrayLiteralExpression(parent):
		return beforePure(parent.AsArrayLiteralExpression().Elements.Nodes)
	case ast.IsCallExpression(parent) || ast.IsNewExpression(parent):
		if parent.Expression() == child {
			return true
		}
		if ast.IsOptionalChain(parent) {
			return false
		}
		return isLiteralPure(source, parent.Expression()) && beforePure(parent.Arguments())
	case ast.IsPropertyAccessExpression(parent):
		return parent.Expression() == child
	case ast.IsElementAccessExpression(parent):
		return parent.Expression() == child || (!ast.IsOptionalChain(parent) && isLiteralPure(source, parent.Expression()))
	case ast.IsBinaryExpression(parent):
		bin := parent.AsBinaryExpression()
		if bin.Left == child {
			return true
		}
		return !isSequentialBinaryOp(bin.OperatorToken.Kind) && isLiteralPure(source, bin.Left)
	case ast.IsConditionalExpression(parent):
		return parent.AsConditionalExpression().Condition == child
	case ast.IsTemplateSpan(parent):
		return true
	case ast.IsTemplateExpression(parent):
		spans := parent.AsTemplateExpression().TemplateSpans.Nodes
		idx := slices.Index(spans, child)
		if idx < 0 {
			idx = 0
		}
		for _, span := range spans[:idx] {
			if !isLiteralPure(source, span.AsTemplateSpan().Expression) {
				return false
			}
		}
		return true
	case ast.IsForOfStatement(parent) || ast.IsForInStatement(parent):
		return parent.Expression() == child
	case ast.IsIfStatement(parent) || ast.IsSwitchStatement(parent):
		return parent.Expression() == child
	}
	return false
}

func isHoistStatementList(node *ast.Node) bool {
	switch node.Kind {
	case ast.KindBlock, ast.KindSourceFile, ast.KindModuleBlock, ast.KindCaseClause:
		return true
	}
	return false
}

func hoistAnchorOf(source *ast.SourceFile, startNode *ast.Node) *hoistAnchorResult {
	child := startNode
	for parent := tsx.Parent(startNode); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsStatement(child) && isHoistStatementList(parent) {
			return &hoistAnchorResult{statement: child}
		}
		if ast.IsArrowFunction(parent) && parent.Body() == child {
			return &hoistAnchorResult{arrow: parent}
		}
		if ast.IsFunctionLike(parent) || isHoistStatementList(parent) {
			return nil
		}
		if !reachesChildPurely(source, parent, child) {
			return nil
		}
	}
	return nil
}

func directAwaits(literal *ast.Node) []*ast.Node {
	var values []*ast.Node
	if ast.IsArrayLiteralExpression(literal) {
		values = literal.AsArrayLiteralExpression().Elements.Nodes
	} else {
		for _, prop := range literal.AsObjectLiteralExpression().Properties.Nodes {
			if ast.IsPropertyAssignment(prop) {
				values = append(values, prop.Initializer())
			} else {
				values = append(values, prop)
			}
		}
	}
	var awaits []*ast.Node
	for _, value := range values {
		unwrapped := skipParenthesesOnly(value)
		if unwrapped != nil && ast.IsAwaitExpression(unwrapped) {
			awaits = append(awaits, unwrapped)
		}
	}
	return awaits
}

func literalAwaiting(call *ast.Node) (literal *ast.Node, awaited *ast.Node) {
	current := tsx.Parent(call)
	for current != nil && ast.IsParenthesizedExpression(current) {
		current = tsx.Parent(current)
	}
	if current == nil || !ast.IsAwaitExpression(current) || skipParenthesesOnly(current.Expression()) != call {
		return nil, nil
	}
	slot := tsx.Parent(current)
	for slot != nil && ast.IsParenthesizedExpression(slot) {
		slot = tsx.Parent(slot)
	}
	if slot != nil && ast.IsPropertyAssignment(slot) {
		slot = tsx.Parent(slot)
	}
	if slot != nil && (ast.IsArrayLiteralExpression(slot) || ast.IsObjectLiteralExpression(slot)) {
		return slot, current
	}
	return nil, nil
}

func needsNoParentheses(literal *ast.Node) bool {
	parent := tsx.Parent(literal)
	if parent == nil {
		return false
	}
	switch {
	case ast.IsVariableDeclaration(parent), ast.IsReturnStatement(parent), ast.IsExpressionStatement(parent),
		ast.IsPropertyAssignment(parent), ast.IsArrayLiteralExpression(parent), ast.IsParenthesizedExpression(parent):
		return true
	case ast.IsCallExpression(parent):
		return parent.Expression() != literal
	case ast.IsBinaryExpression(parent):
		return parent.AsBinaryExpression().Right == literal
	}
	return false
}

func deliberatelySerialNote(source *ast.SourceFile, literal *ast.Node) string {
	branch := literal
	for parent := tsx.Parent(branch); parent != nil && (ast.IsParenthesizedExpression(parent) || ast.IsAsExpression(parent)); parent = tsx.Parent(branch) {
		branch = parent
	}
	conditional := tsx.Parent(branch)
	if conditional == nil || !ast.IsConditionalExpression(conditional) || conditional.AsConditionalExpression().Condition == branch {
		return ""
	}
	c := conditional.AsConditionalExpression()
	sibling := c.WhenTrue
	if c.WhenTrue == branch {
		sibling = c.WhenFalse
	}
	if !strings.Contains(nodeText(source, sibling), "Promise.all") {
		return ""
	}
	return "The other branch already uses Promise.all, so this one looks serial on purpose (for example one shared transaction connection); keep it if so."
}

func assertedConst(source *ast.SourceFile, literal *ast.Node) bool {
	current := literal
	for parent := tsx.Parent(current); parent != nil && ast.IsParenthesizedExpression(parent); parent = tsx.Parent(current) {
		current = parent
	}
	parent := tsx.Parent(current)
	return parent != nil && (ast.IsAsExpression(parent) || ast.IsTypeAssertion(parent)) && nodeText(source, parent.Type()) == "const"
}

func indentUnitOf(text string, indentation string) string {
	if strings.Contains(indentation, "\t") {
		return "\t"
	}
	smallest := -1
	for _, match := range indentStepRe.All(text) {
		if g1, ok := match.Group(1); ok {
			if smallest == -1 || len(g1) < smallest {
				smallest = len(g1)
			}
		}
	}
	if smallest == 4 {
		return "    "
	}
	return "  "
}

func hasMultilineString(source *ast.SourceFile, node *ast.Node) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(child *ast.Node) {
		if found {
			return
		}
		if (ast.IsStringLiteralLike(child) || ast.IsTemplateExpression(child)) && strings.Contains(nodeText(source, child), "\n") {
			found = true
			return
		}
		tsx.ForEachChild(child, visit)
	}
	visit(node)
	return found
}

func relativeLines(source *ast.SourceFile, node *ast.Node) []string {
	base := indentationAt(source.Text(), nodeStart(source, node))
	parts := crlfRe.Split(nodeText(source, node))
	for i, line := range parts {
		if i > 0 && strings.HasPrefix(line, base) {
			parts[i] = line[len(base):]
		}
	}
	return parts
}

func promiseAllLines(source *ast.SourceFile, head string, operands []*ast.Node, tail string, layout promiseAllLayout) []string {
	parts := make([]string, len(operands))
	for i, op := range operands {
		parts[i] = nodeText(source, op)
	}
	single := head + strings.Join(parts, ", ") + tail
	fits := !strings.Contains(single, "\n") && jskit.Length(layout.indentation)+jskit.Length(single) <= literalLineWidth
	if (fits && !layout.forceBreak) || slices.ContainsFunc(operands, func(n *ast.Node) bool { return hasMultilineString(source, n) }) {
		return []string{single}
	}
	lines := []string{head}
	for index, operand := range operands {
		opLines := relativeLines(source, operand)
		if layout.trailingComma || index < len(operands)-1 {
			opLines[len(opLines)-1] += ","
		}
		for _, line := range opLines {
			if line != "" {
				lines = append(lines, layout.unit+line)
			} else {
				lines = append(lines, line)
			}
		}
	}
	lines = append(lines, tail)
	return lines
}

func promiseOperand(awaited *ast.Node) *ast.Node {
	operand := skipParenthesesOnly(awaited.Expression())
	if operand != nil && ast.IsBinaryExpression(operand) && operand.AsBinaryExpression().OperatorToken.Kind == ast.KindCommaToken {
		return awaited.Expression()
	}
	return operand
}

func arrayLiteralFix(source *ast.SourceFile, literal *ast.Node) *sitefix.Result {
	awaits := directAwaits(literal)
	elems := literal.AsArrayLiteralExpression().Elements
	if len(awaits) != len(elems.Nodes) || assertedConst(source, literal) {
		return nil
	}
	text := source.Text()
	indentation := indentationAt(text, nodeStart(source, literal))
	parenthesized := !needsNoParentheses(literal)
	head := "await Promise.all(["
	tail := "])"
	if parenthesized {
		head = "(await Promise.all(["
		tail = "]))"
	}
	operands := make([]*ast.Node, len(awaits))
	for i, awaited := range awaits {
		operands[i] = promiseOperand(awaited)
	}
	lines := promiseAllLines(source, head, operands, tail, promiseAllLayout{
		unit:          indentUnitOf(text, indentation),
		indentation:   indentation,
		forceBreak:    strings.Contains(nodeText(source, literal), "\n"),
		trailingComma: elems.HasTrailingComma(),
	})
	note := deliberatelySerialNote(source, literal)
	if note == "" {
		note = startedTogetherNote
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{replaceNode(source, literal, strings.Join(lines, eolOf(text)+indentation))},
		Note:  note,
	}
}

func awaitsWithin(node *ast.Node, found []*ast.Node) []*ast.Node {
	if ast.IsAwaitExpression(node) {
		found = append(found, node)
	}
	if ast.IsFunctionLike(node) {
		return found
	}
	tsx.ForEachChild(node, func(child *ast.Node) {
		found = awaitsWithin(child, found)
	})
	return found
}

func leadingAwait(value *ast.Node) (awaited *ast.Node, unhoist bool) {
	awaits := awaitsWithin(value, nil)
	if len(awaits) != 1 {
		if len(awaits) == 0 {
			return nil, false
		}
		return nil, true
	}
	current := tsx.Unreparse(value)
	for current != nil {
		if ast.IsAwaitExpression(current) {
			return current, false
		}
		if ast.IsParenthesizedExpression(current) || ast.IsNonNullExpression(current) || ast.IsAsExpression(current) ||
			ast.IsPropertyAccessExpression(current) || ast.IsElementAccessExpression(current) || ast.IsCallExpression(current) {
			current = tsx.Unreparse(current.Expression())
		} else {
			return nil, true
		}
	}
	return nil, true
}

func slotsOf(literal *ast.Node) []literalSlot {
	if ast.IsArrayLiteralExpression(literal) {
		elems := literal.AsArrayLiteralExpression().Elements.Nodes
		slots := make([]literalSlot, len(elems))
		for i, element := range elems {
			value := element
			if ast.IsSpreadElement(element) {
				value = element.Expression()
			}
			slots[i] = literalSlot{node: element, value: value}
		}
		return slots
	}
	props := literal.AsObjectLiteralExpression().Properties.Nodes
	slots := make([]literalSlot, len(props))
	for i, property := range props {
		if ast.IsPropertyAssignment(property) {
			key := ""
			if ast.IsIdentifier(property.Name()) || ast.IsStringLiteral(property.Name()) {
				key = property.Name().Text()
			}
			slots[i] = literalSlot{node: property, value: property.Initializer(), key: key}
		} else if ast.IsSpreadAssignment(property) {
			slots[i] = literalSlot{node: property, value: property.Expression()}
		} else {
			slots[i] = literalSlot{node: property}
		}
	}
	return slots
}

func baseNameForSlot(slot literalSlot, awaited *ast.Node) string {
	if slot.key != "" && identifierNameRe.Test(slot.key) {
		return slot.key + "Result"
	}
	callee := skipParenthesesOnly(awaited.Expression())
	if callee != nil && ast.IsCallExpression(callee) {
		callee = callee.Expression()
	}
	name := ""
	if callee != nil && ast.IsIdentifier(callee) {
		name = callee.Text()
	} else if callee != nil && ast.IsPropertyAccessExpression(callee) {
		name = propertyName(callee)
	}
	if name == "" {
		name = "awaited"
	}
	return name + "Result"
}

func isBindableName(name string) bool {
	if !identifierNameRe.Test(name) || unbindableNames.Has(name) {
		return false
	}
	if token := scanner.StringToToken(name); token != ast.KindUnknown {
		return token < ast.KindFirstReservedWord || token > ast.KindLastReservedWord
	}
	return true
}

func isPropertyNameOnly(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	if parent == nil {
		return false
	}
	if ast.IsPropertyAccessExpression(parent) {
		return parent.Name() == identifier
	}
	if ast.IsQualifiedName(parent) {
		return parent.AsQualifiedName().Right == identifier
	}
	if ast.IsBindingElement(parent) {
		return parent.AsBindingElement().PropertyName == identifier
	}
	if ast.IsImportSpecifier(parent) {
		return parent.AsImportSpecifier().PropertyName == identifier
	}
	return (ast.IsPropertyAssignment(parent) || ast.IsPropertySignatureDeclaration(parent) ||
		ast.IsPropertyDeclaration(parent) || ast.IsMethodDeclaration(parent) ||
		ast.IsMethodSignatureDeclaration(parent) || ast.IsGetAccessorDeclaration(parent) ||
		ast.IsSetAccessorDeclaration(parent)) && parent.Name() == identifier
}

func nameFreeIn(scope *ast.Node, name string) bool {
	free := true
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if !free {
			return
		}
		if ast.IsIdentifier(node) && node.Text() == name && !isPropertyNameOnly(node) {
			free = false
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(scope)
	return free
}

func nameHoistSlots(awaiting []*hoistSlot, scope *ast.Node, source *ast.SourceFile) bool {
	used := jskit.NewSet[string]()
	for _, slot := range awaiting {
		direct := skipParenthesesOnly(slot.value) == slot.awaited
		if direct && slot.key != "" && isBindableName(slot.key) && !used.Has(slot.key) && nameFreeIn(scope, slot.key) {
			slot.name = slot.key
			slot.shorthand = true
		} else {
			base := baseNameForSlot(slot.literalSlot, slot.awaited)
			name, ok := fixkit.FreshName(source, base, nil)
			for suffix := 2; ok && used.Has(name); suffix++ {
				name, ok = fixkit.FreshName(source, base+strconv.Itoa(suffix), nil)
			}
			if !ok {
				return false
			}
			slot.name = name
		}
		used.Add(slot.name)
	}
	return true
}

func slotReplacement(source *ast.SourceFile, slot *hoistSlot) sitefix.Edit {
	target := slot.awaited
	for parent := tsx.Parent(target); parent != nil && ast.IsParenthesizedExpression(parent); parent = tsx.Parent(target) {
		target = parent
	}
	if slot.shorthand && ast.IsPropertyAssignment(slot.node) &&
		shorthandGapRe.Test(source.Text()[slot.node.Name().End():nodeStart(source, target)]) {
		return replaceNode(source, slot.node, slot.name)
	}
	return replaceNode(source, target, slot.name)
}

func reindentHoistEdits(text string, from int, to int, unit string, replacements []sitefix.Edit) []sitefix.Edit {
	var edits []sitefix.Edit
	for offset := strings.IndexByte(text[from:], '\n'); offset != -1; {
		index := from + offset
		start := index + 1
		if start >= to {
			break
		}
		if !blankLineStartRe.Test(text[start:]) {
			edits = indentLine(edits, replacements, start, unit)
		}
		next := strings.IndexByte(text[start:], '\n')
		if next == -1 {
			break
		}
		offset = (start - from) + next
	}
	return edits
}

func hoistLiteralFix(literal *ast.Node, source *ast.SourceFile) *sitefix.Result {
	rawSlots := slotsOf(literal)
	slots := make([]hoistSlot, len(rawSlots))
	var awaiting []*hoistSlot
	for i, s := range rawSlots {
		hs := hoistSlot{literalSlot: s}
		if s.value != nil {
			hs.awaited, hs.unhoist = leadingAwait(s.value)
		}
		if hs.unhoist {
			return nil
		}
		slots[i] = hs
	}
	for i := range slots {
		if slots[i].awaited != nil {
			awaiting = append(awaiting, &slots[i])
		}
	}
	anchor := hoistAnchorOf(source, literal)
	if len(awaiting) < 2 || anchor == nil || (anchor.statement != nil && !startsOwnLine(source, anchor.statement)) {
		return nil
	}
	anchorNode := anchor.statement
	scopeBase := anchor.statement
	if anchor.arrow != nil {
		anchorNode = anchor.arrow
		scopeBase = anchor.arrow.Body()
	}
	scope := fixkit.Ancestor(scopeBase, ast.IsFunctionLike)
	if scope == nil {
		scope = source.AsNode()
	}
	if !nameHoistSlots(awaiting, scope, source) {
		return nil
	}
	text := source.Text()
	indentation := indentationAt(text, nodeStart(source, anchorNode))
	unit := indentUnitOf(text, indentation)
	names := make([]string, len(awaiting))
	operands := make([]*ast.Node, len(awaiting))
	for i, s := range awaiting {
		names[i] = s.name
		operands[i] = promiseOperand(s.awaited)
	}
	hasTrailing := false
	if ast.IsArrayLiteralExpression(literal) {
		hasTrailing = literal.AsArrayLiteralExpression().Elements.HasTrailingComma()
	} else {
		hasTrailing = literal.AsObjectLiteralExpression().Properties.HasTrailingComma()
	}
	layoutIndent := indentation
	if anchor.statement == nil {
		layoutIndent = indentation + unit
	}
	lines := promiseAllLines(source, "const ["+strings.Join(names, ", ")+"] = await Promise.all([", operands, "]);", promiseAllLayout{
		unit:          unit,
		indentation:   layoutIndent,
		trailingComma: hasTrailing,
	})
	replacements := make([]sitefix.Edit, len(awaiting))
	for i, s := range awaiting {
		replacements[i] = slotReplacement(source, s)
	}
	lastAwaitIndex := -1
	lastAwait := awaiting[len(awaiting)-1]
	for i := range slots {
		if &slots[i] == lastAwait {
			lastAwaitIndex = i
		}
	}
	var reordered []string
	for i := 0; i < lastAwaitIndex; i++ {
		s := slots[i]
		if s.awaited == nil && s.value != nil && !isLiteralPure(source, s.value) {
			if s.key != "" {
				reordered = append(reordered, s.key)
			} else {
				reordered = append(reordered, nodeText(source, s.value))
			}
		}
	}
	note := startedTogetherNote
	if len(reordered) > 0 {
		note = "Values computed in the literal (" + strings.Join(reordered, ", ") + ") now run after all the awaited calls, not between them; check none depends on a call that ran before it. " + startedTogetherNote
	}
	if anchor.statement != nil {
		edits := append([]sitefix.Edit{insertLinesBefore(source, anchor.statement, lines)}, replacements...)
		return &sitefix.Result{Edits: edits, Note: note}
	}
	body := anchor.arrow.Body()
	inner := indentation + unit
	eol := eolOf(text)
	dropsParens := ast.IsParenthesizedExpression(body) && tsx.Unreparse(body.Expression()) == literal
	openEnd := nodeStart(source, body)
	closeStart := body.End()
	if dropsParens {
		openEnd = nodeStart(source, literal)
		closeStart = literal.End()
	}
	hoisted := strings.Join(lines, eol+inner)
	edits := []sitefix.Edit{
		{Start: nodeStart(source, body), End: openEnd, NewText: "{" + eol + inner + hoisted + eol + inner + "return "},
		{Start: closeStart, End: body.End(), NewText: ";" + eol + indentation + "}"},
	}
	var reindent []sitefix.Edit
	if !hasMultilineString(source, body) {
		reindent = reindentHoistEdits(text, openEnd, closeStart, unit, replacements)
	}
	edits = append(edits, replacements...)
	edits = append(edits, reindent...)
	return &sitefix.Result{Edits: edits, Note: note}
}

// calleeNameOf is call-syntax calleeName; unwrap drops what may wrap the callee.
func calleeNameOf(call *ast.Node, unwrap func(*ast.Node) *ast.Node) string {
	callee := unwrap(call.Expression())
	if callee == nil {
		return ""
	}
	if ast.IsIdentifier(callee) {
		return callee.Text()
	}
	if ast.IsPropertyAccessExpression(callee) {
		return propertyName(callee)
	}
	return ""
}

func looksLikeWrite(source *ast.SourceFile, awaited *ast.Node) bool {
	operand := skipParenthesesOnly(awaited.Expression())
	if operand == nil {
		return false
	}
	if ast.IsNewExpression(operand) {
		return true
	}
	if !ast.IsCallExpression(operand) {
		return false
	}
	name := calleeNameOf(operand, skipParenthesesOnly)
	if name == "" {
		return false
	}
	if name == "fetch" && len(operand.Arguments()) > 1 {
		return true
	}
	trimmed := strings.TrimPrefix(name, "$")
	words := wordSplitRe.Split(trimmed)
	for i, w := range words {
		words[i] = strings.ToLower(w)
	}
	for i, word := range words {
		if writeVerbs.Has(word) && (i == 0 || joiningWords.Has(words[i-1])) {
			return true
		}
	}
	return false
}

// isTestSourceFile judges the path below the project, so a checkout under a folder named `tests` or `e2e` does not
// make every file a test.
func isTestSourceFile(fileSystem vfs.FS, fileName string) bool {
	if fileSystem == nil {
		return sharedmisc.TestPathKindOf(fileName) != sharedmisc.TestPathNone
	}
	return sharedmisc.TestPathKindInProject(fileSystem, fileName, func(file string) string {
		return requestnode.TestRelativePath(fileSystem, file)
	}) != sharedmisc.TestPathNone
}

func serialLiteralBuilder(fileSystem vfs.FS) sitefix.Builder {
	return func(input sitefix.Input) *sitefix.Result { return serialLiteralFix(fileSystem, input) }
}

func serialLiteralFix(fileSystem vfs.FS, input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	if isTestSourceFile(fileSystem, source.FileName()) {
		return nil
	}
	var literal *ast.Node
	for current := input.Node; current != nil && literal == nil; current = tsx.Parent(current) {
		if ast.IsCallExpression(current) {
			literal, _ = literalAwaiting(current)
		}
	}
	if literal == nil || fixkit.BindingConflict(literal, "Promise", nil) {
		return nil
	}
	// Rebuilding arrays or hoisting values can discard trivia between awaits.
	if fixkit.HasCommentBetween(source.Text(), nodeStart(source, literal), literal.End()) {
		return nil
	}
	for _, awaited := range awaitsWithin(literal, nil) {
		if looksLikeWrite(source, awaited) {
			return nil
		}
	}
	var fix *sitefix.Result
	if ast.IsArrayLiteralExpression(literal) {
		fix = arrayLiteralFix(source, literal)
	}
	if fix == nil {
		fix = hoistLiteralFix(literal, source)
	}
	if fix != nil {
		fix.RequiresReview = true
	}
	return fix
}

// indentLine indents the line at start: through the replacement that begins there, else with an edit of its own. A line
// inside a replacement is left to it.
func indentLine(edits, replacements []sitefix.Edit, start int, unit string) []sitefix.Edit {
	for i := range replacements {
		if replacements[i].Start > start || start >= replacements[i].End {
			continue
		}
		if replacements[i].Start == start {
			replacements[i].NewText = unit + replacements[i].NewText
		}
		return edits
	}
	return append(edits, sitefix.Edit{Start: start, End: start, NewText: unit})
}
