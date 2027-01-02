package source

// Fixes reduce-copy-accumulator and loop-copy-accumulator.

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	objectWordRe         = jsre.MustCompile(`\bObject\b`, "")
	readonlyModifierRe   = jsre.MustCompile(`\b(?:readonly|Readonly|ReadonlyArray|const|satisfies)\b`, "")
	readOnlyArrayNameSet = jskit.NewSet("length", "includes", "indexOf", "at", "join")
)

func copiedAccumulatorStatements(source *ast.SourceFile, literal *ast.Node, accumulator string) []string {
	if ast.IsArrayLiteralExpression(literal) {
		elems := literal.AsArrayLiteralExpression().Elements.Nodes
		if len(elems) <= 1 {
			return nil
		}
		added := elems[1:]
		parts := make([]string, len(added))
		for i, element := range added {
			if ast.IsSpreadElement(element) || ast.IsOmittedExpression(element) {
				return nil
			}
			parts[i] = nodeText(source, element)
		}
		return []string{accumulator + ".push(" + strings.Join(parts, ", ") + ");"}
	}
	props := literal.AsObjectLiteralExpression().Properties.Nodes
	if len(props) <= 1 {
		return nil
	}
	added := props[1:]
	statements := make([]string, 0, len(added))
	for _, property := range added {
		target := propertyTarget(source, property, accumulator)
		if target == "" {
			return nil
		}
		statements = append(statements, target)
	}
	return statements
}

func propertyTarget(source *ast.SourceFile, property *ast.Node, accumulator string) string {
	if ast.IsShorthandPropertyAssignment(property) {
		name := property.Name().Text()
		if name == "__proto__" || property.AsShorthandPropertyAssignment().ObjectAssignmentInitializer != nil {
			return ""
		}
		return accumulator + "." + name + " = " + name + ";"
	}
	if !ast.IsPropertyAssignment(property) {
		return ""
	}
	name := property.Name()
	value := nodeText(source, property.Initializer())
	if ast.IsComputedPropertyName(name) {
		if objectWordRe.Test(source.Text()) {
			return ""
		}
		return "Object.defineProperty(" + accumulator + ", " + nodeText(source, name.AsComputedPropertyName().Expression) + ", { value: " + value + ", writable: true, enumerable: true, configurable: true });"
	}
	if ast.IsIdentifier(name) && name.Text() != "__proto__" {
		return accumulator + "." + name.Text() + " = " + value + ";"
	}
	if ast.IsStringLiteralLike(name) && name.Text() != "__proto__" {
		return accumulator + "[" + nodeText(source, name) + "] = " + value + ";"
	}
	return ""
}

type copySpreadSite struct {
	literal      *ast.Node
	copiedSource *ast.Node
}

func findCopySpread(node *ast.Node) *copySpreadSite {
	spread := fixkit.Ancestor(node, func(current *ast.Node) bool {
		return ast.IsSpreadElement(current) || ast.IsSpreadAssignment(current)
	})
	if spread == nil {
		return nil
	}
	literal := tsx.Parent(spread)
	if literal == nil || (!ast.IsArrayLiteralExpression(literal) && !ast.IsObjectLiteralExpression(literal)) {
		return nil
	}
	var first *ast.Node
	if ast.IsArrayLiteralExpression(literal) {
		elems := literal.AsArrayLiteralExpression().Elements.Nodes
		if len(elems) > 0 {
			first = elems[0]
		}
	} else {
		props := literal.AsObjectLiteralExpression().Properties.Nodes
		if len(props) > 0 {
			first = props[0]
		}
	}
	if first != spread {
		return nil
	}
	copiedSource := skipParenthesesOnly(spread.Expression())
	if copiedSource == nil || !ast.IsIdentifier(copiedSource) {
		return nil
	}
	return &copySpreadSite{literal: literal, copiedSource: copiedSource}
}

func isReduceWithInitial(reduce *ast.Node, callback *ast.Node) bool {
	return reduce != nil &&
		ast.IsCallExpression(reduce) &&
		len(reduce.Arguments()) == 2 &&
		reduce.Arguments()[0] == callback &&
		ast.IsPropertyAccessExpression(reduce.Expression()) &&
		propertyName(reduce.Expression()) == "reduce" &&
		!ast.IsOptionalChain(reduce)
}

func findReduceCallback(literal *ast.Node) (callback *ast.Node, reduce *ast.Node) {
	callback = fixkit.Ancestor(literal, ast.IsFunctionLike)
	if callback == nil {
		return nil, nil
	}
	reduce = tsx.Parent(callback)
	if !isReduceWithInitial(reduce, callback) {
		return nil, nil
	}
	if !ast.IsArrowFunction(callback) && !ast.IsFunctionExpression(callback) {
		return nil, nil
	}
	return callback, reduce
}

func plainAccumulator(callback *ast.Node) (name string, hasType bool, ok bool) {
	params := tsx.Parameters(callback)
	if len(params) == 0 {
		return "", false, false
	}
	acc := params[0].AsParameterDeclaration()
	if !ast.IsIdentifier(acc.Name()) || acc.Initializer != nil || acc.DotDotDotToken != nil {
		return "", false, false
	}
	return acc.Name().Text(), acc.Type != nil, true
}

func skipOuterExprsCopy(node *ast.Node) *ast.Node {
	current := node
	for current != nil && (ast.IsParenthesizedExpression(current) || ast.IsAsExpression(current) || ast.IsSatisfiesExpression(current)) {
		current = current.Expression()
	}
	return current
}

func initialValueAllowsRewrite(source *ast.SourceFile, reduce *ast.Node, hasType bool, wantsArray bool) bool {
	initial := skipOuterExprsCopy(reduce.Arguments()[1])
	if wantsArray {
		if !ast.IsArrayLiteralExpression(initial) {
			return false
		}
	} else {
		if !ast.IsObjectLiteralExpression(initial) {
			return false
		}
	}
	var typeSources []*ast.Node
	typeSources = append(typeSources, reduce.Arguments()[1])
	if typeArgs := reduce.TypeArguments(); len(typeArgs) > 0 {
		typeSources = append(typeSources, typeArgs...)
	}
	if arg0 := reduce.Arguments()[0]; arg0 != nil && ast.IsFunctionLike(arg0) && len(tsx.Parameters(arg0)) > 0 {
		if pt := tsx.DeclaredType(tsx.Parameters(arg0)[0]); pt != nil {
			typeSources = append(typeSources, pt)
		}
	}
	for _, n := range typeSources {
		if n != nil && isReadonlyType(source, n) {
			return false
		}
	}
	if !lookupTypeScriptFile.MatchString(source.FileName()) {
		return true
	}
	return hasType || len(reduce.TypeArguments()) > 0 || skipParenthesesOnly(reduce.Arguments()[1]) != skipOuterExprsCopy(reduce.Arguments()[1])
}

// isReadonlyType reports a type that rejects an in-place write, written out or behind a type alias of this file.
func isReadonlyType(source *ast.SourceFile, node *ast.Node) bool {
	if readonlyModifierRe.Test(nodeText(source, node)) {
		return true
	}
	if !ast.IsTypeReferenceNode(node) {
		return false
	}
	name := nodeText(source, node.AsTypeReferenceNode().TypeName)
	return slices.ContainsFunc(tsx.Statements(source.AsNode()), func(statement *ast.Node) bool {
		return ast.IsTypeAliasDeclaration(statement) && statement.Name().Text() == name &&
			readonlyModifierRe.Test(nodeText(source, statement.AsTypeAliasDeclaration().Type))
	})
}

func accumulatorNote(wantsArray bool) string {
	if wantsArray {
		return "The accumulator is now one fresh array that is changed in place; the initial [] is created per reduce call."
	}
	return "The accumulator is now one fresh object that is changed in place. Computed keys, including \"__proto__\", are defined as own data properties."
}

// A fresh seed alone does not prove exclusive ownership. Another return can
// supply an external accumulator, and parameter defaults can expose the old one.
func privateReducerAccumulator(callback *ast.Node, site *copySpreadSite) bool {
	returned := tsx.Parent(outerParenthesized(site.literal))
	var unsafe func(*ast.Node) bool
	unsafe = func(node *ast.Node) bool {
		if ast.IsReturnStatement(node) && node != returned && nearestFunctionOrFile(node) == callback {
			return true
		}
		if ast.IsCallExpression(node) && !ast.IsOptionalChain(node) {
			callee := skipOuter(node.Expression())
			if ast.IsIdentifier(callee) && callee.Text() == "eval" {
				return true
			}
		}
		if ast.IsIdentifier(node) {
			if node.Text() == site.copiedSource.Text() && node != site.copiedSource {
				return true
			}
			// A regular reducer also exposes the accumulator through arguments[0].
			if node.Text() == "arguments" && ast.IsFunctionExpression(callback) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, unsafe)
	}
	return !slices.ContainsFunc(tsx.Parameters(callback)[1:], unsafe) && !unsafe(callback.Body())
}

func reduceCopyFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	site := findCopySpread(input.Node)
	if site == nil {
		return nil
	}
	callback, reduce := findReduceCallback(site.literal)
	if callback == nil {
		return nil
	}
	accName, hasType, ok := plainAccumulator(callback)
	if !ok || site.copiedSource.Text() != accName || !privateReducerAccumulator(callback, site) {
		return nil
	}
	wantsArray := ast.IsArrayLiteralExpression(site.literal)
	if !initialValueAllowsRewrite(source, reduce, hasType, wantsArray) {
		return nil
	}
	statements := copiedAccumulatorStatements(source, site.literal, accName)
	if statements == nil {
		return nil
	}
	returned := outerParenthesized(site.literal)
	text := source.Text()
	lines := append(statements, "return "+accName+";")
	body := callback.Body()
	if ast.IsBlock(body) {
		statement := tsx.Parent(returned)
		if statement == nil || !ast.IsReturnStatement(statement) || tsx.Parent(statement) != body {
			return nil
		}
		start := nodeStart(source, statement)
		indentation := indentationAt(text, start)
		return &sitefix.Result{
			Edits: []sitefix.Edit{{
				Start:   start,
				End:     statement.End(),
				NewText: strings.Join(lines, "\n"+indentation),
			}},
			Note: accumulatorNote(wantsArray),
		}
	}
	if returned != body {
		return nil
	}
	start := nodeStart(source, body)
	indentation := indentationAt(text, start)
	inner := indentation + arrayCopyIndent
	indented := make([]string, len(lines))
	for i, line := range lines {
		indented[i] = inner + line
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   start,
			End:     body.End(),
			NewText: "{\n" + strings.Join(indented, "\n") + "\n" + indentation + "}",
		}},
		Note: accumulatorNote(wantsArray),
	}
}

func nearestFunctionOrFile(node *ast.Node) *ast.Node {
	return fixkit.Ancestor(node, func(current *ast.Node) bool {
		return ast.IsFunctionLike(current) || ast.IsSourceFile(current)
	})
}

func plainObjectLiteralCopy(literal *ast.Node) bool {
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	for _, property := range literal.AsObjectLiteralExpression().Properties.Nodes {
		if ast.IsSpreadAssignment(property) {
			continue
		}
		if ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property) {
			name := property.Name()
			if ast.IsComputedPropertyName(name) || name.Text() != "__proto__" {
				continue
			}
		}
		return false
	}
	return true
}

func accumulatorDeclaration(source *ast.SourceFile, assignment *ast.Node, name string, wantsObject bool) (decl *ast.Node, scope *ast.Node) {
	scope = nearestFunctionOrFile(assignment)
	if scope == nil {
		return nil, nil
	}
	var declarations []*ast.Node
	valid := true
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if ast.IsVariableDeclaration(current) && ast.IsIdentifier(current.Name()) && current.Name().Text() == name {
			declarations = append(declarations, current)
		}
		if ast.IsParameterDeclaration(current) && coresyntaxast.BindingNames(current.Name(), nil).Has(name) {
			valid = false
		}
		tsx.ForEachChild(current, visit)
	}
	visit(scope)
	if len(declarations) == 0 {
		return nil, nil
	}
	declaration := declarations[len(declarations)-1]
	if !valid || len(declarations) > 1 || declaration == nil || !ast.IsVariableDeclarationList(tsx.Parent(declaration)) {
		return nil, nil
	}
	declList := tsx.Parent(declaration)
	if nearestFunctionOrFile(declaration) != scope || (declList.Flags&ast.NodeFlagsConst) != 0 {
		return nil, nil
	}
	if declaration.Initializer() == nil || (declaration.Type() != nil && isReadonlyType(source, declaration.Type())) {
		return nil, nil
	}
	initial := skipOuterExprsCopy(declaration.Initializer())
	if wantsObject {
		if !plainObjectLiteralCopy(initial) {
			return nil, nil
		}
	} else {
		if !ast.IsArrayLiteralExpression(initial) {
			return nil, nil
		}
	}
	if wantsObject && lookupTypeScriptFile.MatchString(source.FileName()) && declaration.Type() == nil {
		return nil, nil
	}
	return declaration, scope
}

func plainPropertyReadCopy(identifier *ast.Node) bool {
	access := tsx.Parent(identifier)
	if access == nil || (!ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access)) {
		return false
	}
	if access.Expression() != identifier || isAssignmentTarget(access) {
		return false
	}
	consumer := tsx.Parent(outerParenthesized(access))
	if consumer == nil || ast.IsDeleteExpression(consumer) {
		return false
	}
	return !(ast.IsCallExpression(consumer) && skipParenthesesOnly(consumer.Expression()) == access)
}

func allowedAccumulatorUse(identifier *ast.Node, assignment *ast.Node, literal *ast.Node) bool {
	parent := tsx.Parent(identifier)
	if parent == assignment && assignment.AsBinaryExpression().Left == identifier {
		return true
	}
	if parent != nil && ast.IsSpreadElement(parent) && tsx.Parent(parent) != nil && ast.IsArrayLiteralExpression(tsx.Parent(parent)) {
		return tsx.Parent(parent) == literal
	}
	if parent != nil && ast.IsSpreadAssignment(parent) {
		return tsx.Parent(parent) == literal
	}
	if parent != nil && ast.IsReturnStatement(parent) {
		return true
	}
	if ast.IsObjectLiteralExpression(literal) {
		return plainPropertyReadCopy(identifier)
	}
	if parent != nil && ast.IsPropertyAccessExpression(parent) && parent.Expression() == identifier {
		return readOnlyArrayNameSet.Has(propertyName(parent)) && parent.QuestionDotToken() == nil
	}
	return false
}

func onlyLocalReads(scope *ast.Node, name string, assignment *ast.Node, literal *ast.Node) bool {
	safe := true
	var visit func(*ast.Node)
	visit = func(current *ast.Node) {
		if !safe {
			return
		}
		if ast.IsIdentifier(current) && current.Text() == name && !bindsName(current) {
			if nearestFunctionOrFile(current) != scope {
				safe = false
			} else if !allowedAccumulatorUse(current, assignment, literal) {
				safe = false
			}
		}
		tsx.ForEachChild(current, visit)
	}
	visit(scope)
	return safe
}

func loopCopyFix(input sitefix.Input) *sitefix.Result {
	if input.Node == nil || input.File == nil || input.File.Source == nil {
		return nil
	}
	source := input.File.Source
	assignment := fixkit.Ancestor(input.Node, ast.IsBinaryExpression)
	if assignment == nil || assignment.AsBinaryExpression().OperatorToken.Kind != ast.KindEqualsToken {
		return nil
	}
	left := assignment.AsBinaryExpression().Left
	if !ast.IsIdentifier(left) || tsx.Parent(assignment) == nil || !ast.IsExpressionStatement(tsx.Parent(assignment)) {
		return nil
	}
	name := left.Text()
	literal := skipParenthesesOnly(assignment.AsBinaryExpression().Right)
	if literal == nil {
		return nil
	}
	if ast.IsObjectLiteralExpression(literal) {
		return loopObjectCopyFix(source, assignment, literal, name)
	}
	if !ast.IsArrayLiteralExpression(literal) {
		return nil
	}
	elems := literal.AsArrayLiteralExpression().Elements.Nodes
	if len(elems) < 2 || !ast.IsSpreadElement(elems[0]) {
		return nil
	}
	copiedName := skipParenthesesOnly(elems[0].Expression())
	if copiedName == nil || !ast.IsIdentifier(copiedName) || copiedName.Text() != name {
		return nil
	}
	added := elems[1:]
	parts := make([]string, len(added))
	for i, element := range added {
		if ast.IsSpreadElement(element) || ast.IsOmittedExpression(element) {
			return nil
		}
		parts[i] = nodeText(source, element)
	}
	decl, scope := accumulatorDeclaration(source, assignment, name, false)
	if decl == nil || !onlyLocalReads(scope, name, assignment, literal) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   nodeStart(source, assignment),
			End:     assignment.End(),
			NewText: name + ".push(" + strings.Join(parts, ", ") + ")",
		}},
		Note: name + " is only ever read, returned or extended here, so appending in place keeps the same result without copying it each time.",
	}
}

func loopObjectCopyFix(source *ast.SourceFile, assignment *ast.Node, literal *ast.Node, name string) *sitefix.Result {
	props := literal.AsObjectLiteralExpression().Properties.Nodes
	if len(props) != 2 || !ast.IsSpreadAssignment(props[0]) {
		return nil
	}
	copied := skipParenthesesOnly(props[0].Expression())
	if copied == nil || !ast.IsIdentifier(copied) || copied.Text() != name {
		return nil
	}
	stmt := propertyTarget(source, props[1], name)
	if stmt == "" {
		return nil
	}
	decl, scope := accumulatorDeclaration(source, assignment, name, true)
	if decl == nil || !onlyLocalReads(scope, name, assignment, literal) {
		return nil
	}
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   nodeStart(source, assignment),
			End:     assignment.End(),
			NewText: stmt[:len(stmt)-1],
		}},
		Note: name + " is only ever read, returned or extended here, so assigning the key in place keeps the same result without copying it each time. Computed keys, including \"__proto__\", are defined as own data properties.",
	}
}
