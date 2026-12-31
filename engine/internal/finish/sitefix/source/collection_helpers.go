package source

import (
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Helpers shared by the collection lookup fixes, including their lookup declarations.

var lookupTypeScriptFile = regexp.MustCompile(`\.[cm]?tsx?$`)

var readOnlyArrayMembers = []string{"length", "includes", "indexOf", "at", "join"}

// nonMutatingMembers are array members that never change the array they are called on.
var nonMutatingMembers = jskit.NewSet(append(slices.Clone(readOnlyArrayMembers), "lastIndexOf", "map", "filter", "some",
	"every", "find", "findIndex", "findLast", "findLastIndex", "forEach", "reduce", "reduceRight", "slice", "concat",
	"flat", "flatMap", "entries", "keys", "values", "toSorted", "toReversed", "toSpliced", "with")...)

var iteratingMethods = jskit.NewSet("map", "forEach", "filter", "some", "every", "find", "findIndex", "flatMap",
	"reduce")

const arrayCopyIndent = "  "

// placement is where a lookup is built: the code that then runs after it, that code's indentation, and the edits
// inserting the lines.
type placement struct {
	region      *ast.Node
	indentation string
	edits       func(lines ...string) []sitefix.Edit
}

// lookupConstruction is the text around a lookup constructor: open + array + calls + close.
type lookupConstruction struct {
	open, array string
	calls       []string
	close       string
}

func nodeStart(source *ast.SourceFile, node *ast.Node) int { return tsx.Start(source, node) }

func nodeText(source *ast.SourceFile, node *ast.Node) string { return tsx.Text(source, node) }

// propertyName is `access.name.text`.
func propertyName(access *ast.Node) string { return access.AsPropertyAccessExpression().Name().Text() }

func capitalize(text string) string {
	if text == "" {
		return text
	}
	first, size := utf8.DecodeRuneInString(text)
	// text[0] is one UTF-16 unit: half of an astral character is left as it is.
	if first >= 0x10000 {
		return text
	}
	return jskit.ToUpperCase(string(first)) + text[size:]
}

func outerParenthesized(node *ast.Node) *ast.Node {
	current := node
	for parent := tsx.Parent(current); parent != nil && parent.Kind == ast.KindParenthesizedExpression; parent = tsx.Parent(current) {
		current = parent
	}
	return current
}

func bindsName(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	if parent == nil {
		return false
	}
	if ast.IsVariableDeclaration(parent) || ast.IsParameterDeclaration(parent) || ast.IsBindingElement(parent) ||
		ast.IsFunctionLike(parent) || ast.IsClassLike(parent) || ast.IsImportSpecifier(parent) {
		if parent.Name() == identifier {
			return true
		}
	}
	return ast.IsNamespaceImport(parent) || ast.IsImportClause(parent)
}

func declaresNameWithin(node *ast.Node, name string) bool {
	declared := false
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if declared {
			return
		}
		if current.Kind == ast.KindIdentifier && current.Text() == name && bindsName(current) {
			declared = true
		} else {
			tsx.ForEachChild(current, visit)
		}
	}
	visit(node)
	return declared
}

func bindsNameIn(name *ast.Node, wanted string) bool {
	return coresyntaxast.BindingNames(name, nil).Has(wanted)
}

func importedNames(statement *ast.Node) []string {
	clause := statement.AsImportDeclaration().ImportClause
	if clause == nil {
		return nil
	}
	var names []string
	if name := clause.Name(); name != nil {
		names = append(names, name.Text())
	}
	bindings := clause.AsImportClause().NamedBindings
	if bindings != nil && ast.IsNamespaceImport(bindings) {
		names = append(names, bindings.Name().Text())
	} else if bindings != nil {
		for _, specifier := range bindings.Elements() {
			names = append(names, specifier.Name().Text())
		}
	}
	return names
}

// bindingInStatements: whether `name` resolves, at the statement holding child, to a binding that is safe to read
// earlier. The second result is false where the TypeScript returns undefined (keep looking outward).
func bindingInStatements(source *ast.SourceFile, statements []*ast.Node, name string, child *ast.Node) (bool, bool) {
	for _, candidate := range statements {
		switch {
		case candidate.Kind == ast.KindVariableStatement:
			list := candidate.AsVariableStatement().DeclarationList
			declares := false
			for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
				if bindsNameIn(declaration.Name(), name) {
					declares = true
					break
				}
			}
			if !declares {
				continue
			}
			return list.Flags&ast.NodeFlagsConst != 0 && candidate.End() <= nodeStart(source, child), true
		case candidate.Kind == ast.KindFunctionDeclaration && candidate.Name() != nil && candidate.Name().Text() == name:
			return true, true
		case candidate.Kind == ast.KindClassDeclaration && candidate.Name() != nil && candidate.Name().Text() == name:
			return false, true
		case candidate.Kind == ast.KindImportDeclaration && slices.Contains(importedNames(candidate), name):
			return true, true
		}
	}
	return false, false
}

func declarationsBind(list *ast.Node, name string) bool {
	for _, declaration := range list.AsVariableDeclarationList().Declarations.Nodes {
		if bindsNameIn(declaration.Name(), name) {
			return true
		}
	}
	return false
}

func boundBefore(source *ast.SourceFile, statement *ast.Node, name string) bool {
	child := statement
	for scope := tsx.Parent(statement); scope != nil; child, scope = scope, tsx.Parent(scope) {
		switch {
		case ast.IsBlock(scope) || scope.Kind == ast.KindSourceFile || ast.IsModuleBlock(scope):
			if available, decided := bindingInStatements(source, tsx.Statements(scope), name, child); decided {
				return available
			}
		case ast.IsFunctionLike(scope):
			for _, parameter := range tsx.Parameters(scope) {
				if bindsNameIn(parameter.Name(), name) {
					return true
				}
			}
		case scope.Kind == ast.KindForStatement || scope.Kind == ast.KindForOfStatement || scope.Kind == ast.KindForInStatement:
			initializer := scope.Initializer()
			if initializer != nil && initializer.Kind == ast.KindVariableDeclarationList && declarationsBind(initializer, name) {
				return false
			}
		case scope.Kind == ast.KindCatchClause:
			if declaration := scope.AsCatchClause().VariableDeclaration; declaration != nil && bindsNameIn(declaration.Name(), name) {
				return false
			}
		}
	}
	return false
}

// iteration is a loop statement, or an array-iteration callback (callback set).
type iteration struct {
	node     *ast.Node
	callback *ast.Node
}

func isLoopKind(kind ast.Kind) bool {
	switch kind {
	case ast.KindForOfStatement, ast.KindForInStatement, ast.KindForStatement, ast.KindWhileStatement, ast.KindDoStatement:
		return true
	}
	return false
}

// enclosingIteration is the nearest loop statement or array-iteration callback around node, inside the same function.
func enclosingIteration(node *ast.Node) (iteration, bool) {
	for current := tsx.Parent(node); current != nil; current = tsx.Parent(current) {
		if isLoopKind(current.Kind) {
			return iteration{node: current}, true
		}
		if ast.IsFunctionLike(current) {
			return callbackIteration(current)
		}
	}
	return iteration{}, false
}

// callbackIteration is the array iteration fn is the callback of.
func callbackIteration(fn *ast.Node) (iteration, bool) {
	call := tsx.Parent(fn)
	if call == nil || call.Kind != ast.KindCallExpression {
		return iteration{}, false
	}
	arguments := call.Arguments()
	callee := call.Expression()
	if len(arguments) > 0 && arguments[0] == fn && callee.Kind == ast.KindPropertyAccessExpression &&
		iteratingMethods.Has(propertyName(callee)) {
		return iteration{node: call, callback: fn}, true
	}
	return iteration{}, false
}

// isIterationCallback: a callback of map/filter/some/... runs synchronously inside the statement that iterates.
func isIterationCallback(function *ast.Node) bool {
	body := function.Body()
	if body == nil {
		return false
	}
	found, ok := enclosingIteration(body)
	return ok && found.callback == function
}

func startsOwnLine(source *ast.SourceFile, statement *ast.Node) bool {
	text := source.Text()
	at := nodeStart(source, statement)
	return strings.Trim(text[lineStart(text, at):at], " \t") == ""
}

// insertLinesBefore inserts whole lines before the line that holds node, matching that line's indentation.
func insertLinesBefore(source *ast.SourceFile, node *ast.Node, lines []string) sitefix.Edit {
	text := source.Text()
	at := lineStart(text, nodeStart(source, node))
	indentation := indentationAt(text, at)
	var inserted strings.Builder
	for _, line := range lines {
		inserted.WriteString(indentation + line + "\n")
	}
	return sitefix.Edit{Start: at, End: at, NewText: inserted.String()}
}

func statementPlacement(source *ast.SourceFile, statement *ast.Node, name string) *placement {
	if !startsOwnLine(source, statement) || declaresNameWithin(statement, name) || !boundBefore(source, statement, name) {
		return nil
	}
	return &placement{
		region:      statement,
		indentation: indentationAt(source.Text(), nodeStart(source, statement)),
		edits: func(lines ...string) []sitefix.Edit {
			return []sitefix.Edit{insertLinesBefore(source, statement, lines)}
		},
	}
}

func enclosingStatement(node *ast.Node) *ast.Node {
	return fixkit.Ancestor(node, func(current *ast.Node) bool {
		parent := tsx.Parent(current)
		return ast.IsStatement(current) && parent != nil && (ast.IsBlock(parent) || parent.Kind == ast.KindSourceFile)
	})
}

// arrowPlacement gives an expression-bodied arrow function a block body that builds the lookup first and returns the
// expression.
func arrowPlacement(source *ast.SourceFile, arrow *ast.Node, name string) *placement {
	body := arrow.Body()
	text := source.Text()
	if declaresNameWithin(body, name) {
		return nil
	}
	declaredByParameter := false
	for _, parameter := range tsx.Parameters(arrow) {
		if bindsNameIn(parameter.Name(), name) {
			declaredByParameter = true
			break
		}
	}
	if !declaredByParameter {
		statement := enclosingStatement(arrow)
		if statement == nil || declaresNameWithin(statement, name) || !boundBefore(source, statement, name) {
			return nil
		}
	}
	arrowToken := arrow.AsArrowFunction().EqualsGreaterThanToken
	bodyStart := nodeStart(source, body)
	gap := text[arrowToken.End():bodyStart]
	if !isBlank(gap) {
		return nil
	}
	// A multi-line body that starts after `=>` would sit under-indented behind `return`.
	bodyOnOwnLine := strings.Contains(gap, "\n")
	if !bodyOnOwnLine && strings.Contains(text[bodyStart:body.End()], "\n") {
		return nil
	}
	outer := indentationAt(text, nodeStart(source, arrowToken))
	inner := outer + arrayCopyIndent
	if bodyOnOwnLine {
		inner = indentationAt(text, bodyStart)
	}
	eol := "\n"
	if strings.Contains(text, "\r\n") {
		eol = "\r\n"
	}
	return &placement{
		region:      body,
		indentation: inner,
		edits: func(lines ...string) []sitefix.Edit {
			return []sitefix.Edit{
				{Start: arrowToken.End(), End: bodyStart,
					NewText: " {" + eol + inner + strings.Join(lines, eol+inner) + eol + inner + "return "},
				{Start: body.End(), End: body.End(), NewText: ";" + eol + outer + "}"},
			}
		},
	}
}

// hoistPlacement is where a lookup of name can be built once for the iteration holding node.
func hoistPlacement(source *ast.SourceFile, node *ast.Node, name string) *placement {
	found, ok := enclosingIteration(node)
	if !ok {
		return nil
	}
	iterationNode := found.node
	if iterationNode.Kind == ast.KindForOfStatement || iterationNode.Kind == ast.KindForInStatement {
		statement := iterationNode.AsForInOrOfStatement().Statement
		if fixkit.Ancestor(node, func(current *ast.Node) bool { return current == statement }) == nil {
			return nil
		}
	}
	for current := iterationNode; current != nil; current = tsx.Parent(current) {
		if ast.IsClassLike(current) {
			return nil
		}
		if parent := tsx.Parent(current); ast.IsStatement(current) && parent != nil &&
			(ast.IsBlock(parent) || parent.Kind == ast.KindSourceFile) {
			return statementPlacement(source, current, name)
		}
		if ast.IsFunctionLike(current) && !isIterationCallback(current) {
			if current.Kind == ast.KindArrowFunction && !ast.IsBlock(current.Body()) {
				return arrowPlacement(source, current, name)
			}
			return nil
		}
	}
	return nil
}

// outermostPlacement keeps moving a hoistPlacement out through enclosing iterations that never change source.
func outermostPlacement(sourceFile *ast.SourceFile, node *ast.Node, rootName string, source string) *placement {
	current := hoistPlacement(sourceFile, node, rootName)
	for current != nil {
		outer := hoistPlacement(sourceFile, current.region, rootName)
		if outer == nil || !onlyReadOnlyMembers(sourceFile, outer.region, rootName, source) {
			return current
		}
		current = outer
	}
	return nil
}

// plainChainRoot is the identifier at the root of `a` or `a.b.c` without optional chaining, calls or element access.
func plainChainRoot(node *ast.Node) *ast.Node {
	if node.Kind == ast.KindIdentifier {
		return node
	}
	if node.Kind == ast.KindPropertyAccessExpression && node.QuestionDotToken() == nil {
		return plainChainRoot(node.Expression())
	}
	return nil
}

func isAssignmentTarget(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if parent == nil {
		return false
	}
	if parent.Kind == ast.KindBinaryExpression && parent.AsBinaryExpression().Left == node {
		operator := parent.AsBinaryExpression().OperatorToken.Kind
		return operator >= ast.KindFirstAssignment && operator <= ast.KindLastAssignment
	}
	switch parent.Kind {
	case ast.KindPrefixUnaryExpression:
		return parent.AsPrefixUnaryExpression().Operand == node
	case ast.KindPostfixUnaryExpression:
		return parent.AsPostfixUnaryExpression().Operand == node
	}
	return false
}

// chainReads walks the uses of rootName in region (not as a property name): check returns false to stop with an
// unsafe use, and skip true to accept a use without looking at its chain.
func chainReads(source *ast.SourceFile, region *ast.Node, rootName string, check func(current *ast.Node) bool) bool {
	safe := true
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if !safe {
			return
		}
		parent := tsx.Parent(current)
		isName := parent != nil && parent.Kind == ast.KindPropertyAccessExpression && parent.Name() == current
		if current.Kind == ast.KindIdentifier && current.Text() == rootName && !isName {
			safe = check(current)
		} else {
			tsx.ForEachChild(current, visit)
		}
	}
	visit(region)
	return safe
}

// chainOf climbs from the root identifier through property accesses until it reads chainText.
func chainOf(source *ast.SourceFile, identifier *ast.Node, chainText string) *ast.Node {
	chain := identifier
	for nodeText(source, chain) != chainText {
		parent := tsx.Parent(chain)
		if parent == nil || parent.Kind != ast.KindPropertyAccessExpression {
			break
		}
		chain = parent
	}
	return chain
}

// onlyReadThroughChain: every use of rootName in region reads exactly chainText.
func onlyReadThroughChain(source *ast.SourceFile, region *ast.Node, rootName string, chainText string) bool {
	return chainReads(source, region, rootName, func(current *ast.Node) bool {
		chain := chainOf(source, current, chainText)
		return nodeText(source, chain) == chainText && !isAssignmentTarget(chain)
	})
}

// isTruthinessTest: a bare read of the chain root that only tests it.
func isTruthinessTest(identifier *ast.Node) bool {
	node := outerParenthesized(identifier)
	parent := tsx.Parent(node)
	if parent == nil {
		return false
	}
	switch parent.Kind {
	case ast.KindBinaryExpression:
		operator := parent.AsBinaryExpression().OperatorToken.Kind
		isLogical := operator == ast.KindAmpersandAmpersandToken || operator == ast.KindBarBarToken
		return parent.AsBinaryExpression().Left == node && isLogical
	case ast.KindPrefixUnaryExpression:
		return parent.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken
	case ast.KindConditionalExpression:
		return parent.AsConditionalExpression().Condition == node
	case ast.KindIfStatement, ast.KindWhileStatement:
		return parent.Expression() == node
	}
	return false
}

// onlyGuardedChainReads: every use of rootName in region reads chainText or only tests the root.
func onlyGuardedChainReads(source *ast.SourceFile, region *ast.Node, rootName string, chainText string) bool {
	return chainReads(source, region, rootName, func(current *ast.Node) bool {
		if isTruthinessTest(current) {
			return true
		}
		chain := chainOf(source, current, chainText)
		return nodeText(source, chain) == chainText && !isAssignmentTarget(chain)
	})
}

// onlyReadOnlyMembers: every use of rootName in region reads chainText through a non-mutating array member, or
// spreads it into a new array.
func onlyReadOnlyMembers(source *ast.SourceFile, region *ast.Node, rootName string, chainText string) bool {
	return chainReads(source, region, rootName, func(current *ast.Node) bool {
		chain := chainOf(source, current, chainText)
		member := tsx.Parent(chain)
		readsMember := member != nil && member.Kind == ast.KindPropertyAccessExpression && member.Expression() == chain &&
			nonMutatingMembers.Has(propertyName(member))
		spreadsCopy := member != nil && member.Kind == ast.KindSpreadElement && tsx.Parent(member) != nil &&
			tsx.Parent(member).Kind == ast.KindArrayLiteralExpression
		return nodeText(source, chain) == chainText && (readsMember || spreadsCopy)
	})
}

func mentionsName(node *ast.Node, name string) bool {
	found := false
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if found {
			return
		}
		if current.Kind == ast.KindIdentifier && current.Text() == name {
			found = true
		} else {
			tsx.ForEachChild(current, visit)
		}
	}
	visit(node)
	return found
}

// identifiersIn is every identifier text of the file.
func identifiersIn(source *ast.SourceFile) map[string]bool {
	names := map[string]bool{}
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if node.Kind == ast.KindIdentifier {
			names[node.Text()] = true
		}
	})
	return names
}

// freshName is base, or base with the first free numeric suffix below 100, among the identifiers of the file.
func freshName(taken map[string]bool, base string) (string, bool) {
	if !taken[base] {
		return base, true
	}
	for suffix := 2; suffix < 100; suffix++ {
		if name := base + strconv.Itoa(suffix); !taken[name] {
			return name, true
		}
	}
	return "", false
}

const maxLookupLineLength = 100

// constructionLines is `head` followed by `open array.calls() close;`, on one line when that fits.
func constructionLines(indentation string, head string, construction lookupConstruction) []string {
	width := func(line string) int {
		return jskit.Length(strings.ReplaceAll(indentation, "\t", "    ")) + jskit.Length(line)
	}
	calls := strings.Join(construction.calls, "")
	oneLine := head + construction.open + construction.array + calls + construction.close + ";"
	if width(oneLine) <= maxLookupLineLength {
		return []string{oneLine}
	}
	unit := arrayCopyIndent
	if strings.Contains(indentation, "\t") {
		unit = "\t"
	}
	argument := unit + construction.array + calls + ","
	body := []string{argument}
	if width(argument) > maxLookupLineLength && len(construction.calls) > 0 {
		body = []string{unit + construction.array}
		for index, call := range construction.calls {
			line := unit + unit + call
			if index == len(construction.calls)-1 {
				line += ","
			}
			body = append(body, line)
		}
	}
	lines := append([]string{head + construction.open}, body...)
	return append(lines, construction.close+";")
}

// declaredLookup is the lookup to declare: its name, where it goes, what builds it and whether it is built at once.
type declaredLookup struct {
	name         string
	where        *placement
	construction lookupConstruction
	eager        bool
}

// lookupDeclarations builds the declaration lines of an eager or lazy lookup and the expression that reads it.
func lookupDeclarations(source *ast.SourceFile, taken map[string]bool, lookup declaredLookup) ([]string, string, bool) {
	name, where, construction := lookup.name, lookup.where, lookup.construction
	if lookup.eager {
		return constructionLines(where.indentation, "const "+name+" = ", construction), name, true
	}
	factory, ok := freshName(taken, "build"+capitalize(name))
	if !ok {
		return nil, "", false
	}
	returnType := "ReturnType"
	if mentionsName(source.AsNode(), returnType) {
		if mentionsName(source.AsNode(), "globalThis") {
			return nil, "", false
		}
		returnType = "globalThis.ReturnType"
	}
	typeText := returnType + "<typeof " + factory + ">"
	declaration := "/** @type {" + typeText + "} */ let " + name + ";"
	if lookupTypeScriptFile.MatchString(source.FileName()) {
		declaration = "let " + name + ": " + typeText + ";"
	}
	lines := constructionLines(where.indentation, "const "+factory+" = () => ", construction)
	return append(lines, declaration), "(" + name + " ??= " + factory + "())", true
}

// allOnlyReadMembers is onlyReadOnlyMembers for every region, stopping at the first that fails.
func allOnlyReadMembers(source *ast.SourceFile, regions []*ast.Node, name, chain string) bool {
	for _, region := range regions {
		if !onlyReadOnlyMembers(source, region, name, chain) {
			return false
		}
	}
	return true
}
