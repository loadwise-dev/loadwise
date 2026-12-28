package serviceloops

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type batchTargetResult struct {
	name     string
	existing *ast.Node
}

var (
	crlfSplitRe  = jsre.MustCompile(`\r?\n`, "")
	whitespaceRe = jsre.MustCompile(`\s+`, "g")
)

func siblingDeclarations(declaration *ast.Node) []*ast.Node {
	parent := tsx.Parent(declaration)
	if parent == nil {
		return nil
	}
	if ast.IsClassLike(parent) {
		return parent.Members()
	}
	if ast.IsSourceFile(parent) {
		return parent.AsSourceFile().Statements.Nodes
	}
	if ast.IsModuleBlock(parent) {
		return parent.AsModuleBlock().Statements.Nodes
	}
	return nil
}

func declaredName(declaration *ast.Node) string {
	var name *ast.Node
	if ast.IsClassElement(declaration) || ast.IsFunctionDeclaration(declaration) || ast.IsClassDeclaration(declaration) {
		name = declaration.Name()
	}
	if name != nil && ast.IsIdentifier(name) {
		return name.Text()
	}
	return ""
}

func sameLines(source *ast.SourceFile, declaration *ast.Node, lines []string) bool {
	normalized := func(text string) string {
		parts := crlfSplitRe.Split(text)
		var out []string
		for _, line := range parts {
			trimmed := jskit.Trim(line)
			if trimmed != "" {
				out = append(out, trimmed)
			}
		}
		return strings.Join(out, "\n")
	}
	return normalized(fixkit.TextOf(source, declaration)) == normalized(strings.Join(lines, "\n"))
}

func unaryFunctionNamed(source *ast.SourceFile, name string) bool {
	for _, statement := range source.Statements.Nodes {
		if ast.IsFunctionDeclaration(statement) &&
			statement.Name() != nil && statement.Name().Text() == name &&
			len(tsx.Parameters(statement)) == 1 &&
			tsx.Parameters(statement)[0].AsParameterDeclaration().DotDotDotToken == nil {
			return true
		}
	}
	return false
}

func cloneMap(src map[string]string) map[string]string {
	dst := make(map[string]string, len(src)+1)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

// canonical reads node's text from source, its own file, and looks up one-parameter functions in declarations, the
// helper's file: the generated expression is parsed on its own and declares none.
func canonical(node *ast.Node, names map[string]string, source, declarations *ast.SourceFile, depth int) string {
	if ast.IsParenthesizedExpression(node) {
		return canonical(tsx.Unreparse(node.Expression()), names, source, declarations, depth)
	}
	if ast.IsIdentifier(node) {
		parent := tsx.Parent(node)
		propertyName := parent != nil &&
			(ast.IsPropertyAccessExpression(parent) || ast.IsPropertyAssignment(parent)) &&
			parent.Name() == node
		if propertyName {
			return node.Text()
		}
		if mapped, ok := names[node.Text()]; ok {
			return mapped
		}
		return node.Text()
	}
	if ast.IsArrowFunction(node) && len(tsx.Parameters(node)) == 1 && ast.IsIdentifier(tsx.Parameters(node)[0].Name()) {
		parameter := tsx.Parameters(node)[0].Name().Text()
		body := node.Body()
		if ast.IsParenthesizedExpression(body) {
			body = tsx.Unreparse(body.Expression())
		}
		forwards := ast.IsCallExpression(body) &&
			ast.IsIdentifier(body.Expression()) &&
			len(body.Arguments()) == 1 &&
			ast.IsIdentifier(body.Arguments()[0]) &&
			body.Arguments()[0].Text() == parameter &&
			unaryFunctionNamed(declarations, body.Expression().Text())
		if forwards {
			return canonical(body.Expression(), names, source, declarations, depth)
		}
		inner := cloneMap(names)
		inner[parameter] = fmt.Sprintf("$arrow%d", depth)
		return "(" + inner[parameter] + ")=>" + canonical(node.Body(), inner, source, declarations, depth+1)
	}
	if ast.IsArrowFunction(node) || ast.IsFunctionExpression(node) {
		return "#" + fixkit.TextOf(source, node)
	}
	var children []string
	tsx.ForEachChild(node, func(child *ast.Node) {
		children = append(children, canonical(child, names, source, declarations, depth))
	})
	if len(children) > 0 {
		// The operator of `-value` is not a child node.
		operator := ""
		if ast.IsPrefixUnaryExpression(node) {
			operator = fmt.Sprintf("/%d", node.AsPrefixUnaryExpression().Operator)
		} else if ast.IsPostfixUnaryExpression(node) {
			operator = fmt.Sprintf("/%d", node.AsPostfixUnaryExpression().Operator)
		}
		return fmt.Sprintf("%d%s(%s)", node.Kind, operator, strings.Join(children, ","))
	}
	return fmt.Sprintf("%d:%s", node.Kind, fixkit.TextOf(source, node))
}

func parsedExpression(text string, source *ast.SourceFile) (*ast.Node, *ast.SourceFile) {
	parsed := sitefix.Parse(source.FileName(), "("+text+");", sitefix.ScriptKindOf(source.FileName()))
	if len(parsed.Statements.Nodes) > 0 && ast.IsExpressionStatement(parsed.Statements.Nodes[0]) {
		return parsed.Statements.Nodes[0].Expression(), parsed
	}
	return nil, nil
}

func emptyListGuard(source *ast.SourceFile, statement *ast.Node, listName string) bool {
	if !ast.IsIfStatement(statement) || statement.AsIfStatement().ElseStatement != nil {
		return false
	}
	thenStmt := statement.AsIfStatement().ThenStatement
	if ast.IsBlock(thenStmt) && len(tsx.Statements(thenStmt)) == 1 {
		thenStmt = tsx.Statements(thenStmt)[0]
	}
	if !ast.IsReturnStatement(thenStmt) || thenStmt.Expression() != nil {
		return false
	}
	condition := whitespaceRe.Replace(fixkit.TextOf(source, statement.AsIfStatement().Expression), func(*jsre.Match) string { return "" })
	return condition == "!"+listName+".length" ||
		condition == listName+".length===0" ||
		condition == listName+".length<1"
}

func equivalentWrite(member *ast.Node, callee calleeHelper, write *writePlan, itemIndex int) bool {
	declaration := callee.declaration
	source := callee.file.Source
	if member == declaration ||
		member.Kind != declaration.Kind ||
		!(ast.IsMethodDeclaration(member) || ast.IsFunctionDeclaration(member)) ||
		member.Body() == nil ||
		!ast.IsBlock(member.Body()) ||
		len(tsx.Parameters(member)) != len(tsx.Parameters(declaration)) ||
		hasModifier(member, ast.KindStaticKeyword) != hasModifier(declaration, ast.KindStaticKeyword) {
		return false
	}
	memberParameterNames := simpleParameterNames(member)
	if memberParameterNames == nil {
		return false
	}
	for i, parameter := range tsx.Parameters(declaration) {
		other := tsx.Parameters(member)[i]
		typeText := func(candidate *ast.Node) string {
			if declaredType := tsx.DeclaredType(candidate); declaredType != nil {
				return fixkit.TextOf(source, declaredType)
			}
			return ""
		}
		if i != itemIndex {
			if typeText(parameter) != typeText(other) {
				return false
			}
			continue
		}
		itemType, otherType := tsx.DeclaredType(parameter), tsx.DeclaredType(other)
		if itemType == nil || otherType == nil {
			if itemType != nil || otherType != nil {
				return false
			}
			continue
		}
		item := fixkit.TextOf(source, itemType)
		ot := fixkit.TextOf(source, otherType)
		if ot != item+"[]" && ot != "readonly "+item+"[]" && ot != "Array<"+item+">" && ot != "ReadonlyArray<"+item+">" {
			return false
		}
	}
	listName := memberParameterNames[itemIndex]
	var statements []*ast.Node
	for _, stmt := range tsx.Statements(member.Body()) {
		if !emptyListGuard(source, stmt, listName) {
			statements = append(statements, stmt)
		}
	}
	if len(statements) != 1 || !(ast.IsExpressionStatement(statements[0]) || ast.IsReturnStatement(statements[0])) {
		return false
	}
	stmt := statements[0]
	if stmt.Expression() == nil {
		return false
	}
	awaited := unwrap(stmt.Expression())
	if !ast.IsAwaitExpression(awaited) {
		return false
	}
	positions := func(parameterNames []string, list string) map[string]string {
		m := make(map[string]string, len(parameterNames))
		for i, name := range parameterNames {
			if i == itemIndex {
				m[name] = list
			} else {
				m[name] = fmt.Sprintf("$argument%d", i)
			}
		}
		return m
	}
	handlerText := ""
	if write.handler != nil {
		handlerText = ".catch(" + fixkit.TextOf(source, write.handler) + ")"
	}
	expectedNode, expectedSource := parsedExpression(write.batchCall(listName, write.parameterNames[itemIndex])+handlerText, source)
	if expectedNode == nil {
		return false
	}
	ownNames := positions(memberParameterNames, "$list")
	expectedNames := positions(write.parameterNames, "$item")
	expectedNames[listName] = "$list"
	return canonical(awaited.Expression(), ownNames, source, source, 0) ==
		canonical(expectedNode, expectedNames, expectedSource, source, 0)
}

func batchTarget(callee calleeHelper, lines []string, write *writePlan, itemIndex int) *batchTargetResult {
	declaration := callee.declaration
	source := callee.file.Source
	name := fixkit.TextOf(source, declaration.Name()) + "Many"
	siblings := siblingDeclarations(declaration)
	var sameName *ast.Node
	for _, sibling := range siblings {
		if declaredName(sibling) == name {
			sameName = sibling
			break
		}
	}
	if sameName != nil {
		replaced := make([]string, len(lines))
		for i, line := range lines {
			replaced[i] = strings.Replace(line, "BATCH_NAME", name, 1)
		}
		if sameLines(source, sameName, replaced) || (write != nil && equivalentWrite(sameName, callee, write, itemIndex)) {
			return &batchTargetResult{name: name, existing: sameName}
		}
		return nil
	}
	if write != nil {
		for _, sibling := range siblings {
			if !equivalentWrite(sibling, callee, write, itemIndex) {
				continue
			}
			if eqName := declaredName(sibling); eqName != "" {
				return &batchTargetResult{name: eqName, existing: sibling}
			}
			break
		}
	}
	if ast.IsFunctionDeclaration(declaration) && fixkit.NameTaken(source, name) {
		return nil
	}
	return &batchTargetResult{name: name}
}

func callableFrom(existing *ast.Node, call *ast.Node) bool {
	hidden := hasModifier(existing, ast.KindPrivateKeyword) ||
		hasModifier(existing, ast.KindProtectedKeyword) ||
		(ast.IsClassElement(existing) && existing.Name() != nil && ast.IsPrivateIdentifier(existing.Name()))
	if !hidden {
		return true
	}
	for current := call.Parent; current != nil; current = current.Parent {
		if ast.IsClassLike(current) {
			return current == existing.Parent
		}
	}
	return false
}
