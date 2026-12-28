package queryloops

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	typeScriptFileRe    = jsre.MustCompile(`\.[cm]?tsx?$`, "i")
	identifierPatternRe = jsre.MustCompile(`^[A-Za-z_$][\w$]*$`, "")
	pluralYRe           = jsre.MustCompile(`[^aeiou]y$`, "")
	pluralEsRe          = jsre.MustCompile(`(?:s|x|ch|sh)$`, "")
	camelCaseRe         = jsre.MustCompile(`(?<!_)_+([a-z0-9])`, "g")
)

func findingString(obj *jsv.Object, key string) string {
	s, _ := obj.String(key)
	return s
}

func isMethodCall(call *ast.Node) bool {
	return call != nil && ast.IsCallExpression(call) && ast.IsPropertyAccessExpression(call.Expression())
}

func bindingNames(pattern *ast.Node) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node == nil {
			return
		}
		if ast.IsIdentifier(node) {
			names.Add(node.Text())
			return
		}
		if ast.IsObjectBindingPattern(node) || ast.IsArrayBindingPattern(node) {
			for _, elem := range node.AsBindingPattern().Elements.Nodes {
				if ast.IsBindingElement(elem) {
					visit(elem.Name())
				}
			}
		}
	}
	visit(pattern)
	return names
}

func someNode(root *ast.Node, predicate func(*ast.Node) bool) bool {
	if root == nil {
		return false
	}
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found || node == nil {
			return
		}
		if predicate(node) {
			found = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(root)
	return found
}

func outerParentheses(expression *ast.Node) *ast.Node {
	current := expression
	for current != nil {
		parent := tsx.Parent(current)
		if parent == nil || !ast.IsParenthesizedExpression(parent) {
			break
		}
		current = parent
	}
	return current
}

func skipParentheses(expression *ast.Node) *ast.Node {
	current := tsx.Unreparse(expression)
	for current != nil && ast.IsParenthesizedExpression(current) {
		current = tsx.Unreparse(current.Expression())
	}
	return current
}

func startsLine(source *ast.SourceFile, node *ast.Node) bool {
	text := source.Text()
	start := fixkit.Start(source, node)
	return jskit.Trim(text[fixkit.LineStart(text, start):start]) == ""
}

func textWith(source *ast.SourceFile, node *ast.Node, edits []sitefix.Edit) string {
	start := fixkit.Start(source, node)
	result := fixkit.TextOf(source, node)
	sorted := slices.Clone(edits)
	slices.SortStableFunc(sorted, func(left, right sitefix.Edit) int {
		return right.Start - left.Start
	})
	for _, edit := range sorted {
		from := edit.Start - start
		to := edit.End - start
		if from < 0 {
			from = 0
		}
		if to > len(result) {
			to = len(result)
		}
		if from > to {
			from = to
		}
		result = result[:from] + edit.NewText + result[to:]
	}
	return result
}

func inSlot(target *ast.Node, text string) string {
	parent := tsx.Parent(target)
	if parent == nil {
		return "(" + text + ")"
	}
	bare := (ast.IsVariableDeclaration(parent) && tsx.Unreparse(parent.Initializer()) == target) ||
		(ast.IsBinaryExpression(parent) &&
			parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken &&
			parent.AsBinaryExpression().Right == target) ||
		ast.IsReturnStatement(parent) ||
		ast.IsExpressionStatement(parent) ||
		ast.IsParenthesizedExpression(parent) ||
		ast.IsArrayLiteralExpression(parent) ||
		(ast.IsPropertyAssignment(parent) && tsx.Unreparse(parent.Initializer()) == target) ||
		(ast.IsCallExpression(parent) && slices.Contains(parent.Arguments(), target))
	if bare {
		return text
	}
	return "(" + text + ")"
}

func isReference(identifier *ast.Node) bool {
	parent := tsx.Parent(identifier)
	if parent == nil {
		return true
	}
	if (ast.IsPropertyAccessExpression(parent) || ast.IsPropertyAssignment(parent)) && parent.Name() == identifier {
		return false
	}
	if ast.IsBindingElement(parent) && parent.PropertyName() == identifier {
		return false
	}
	return !ast.IsTypeReferenceNode(parent) && !ast.IsQualifiedName(parent)
}

func mutationTarget(node *ast.Node) *ast.Node {
	if ast.IsBinaryExpression(node) {
		op := node.AsBinaryExpression().OperatorToken.Kind
		if op >= ast.KindFirstAssignment && op <= ast.KindLastAssignment {
			return node.AsBinaryExpression().Left
		}
	}
	if ast.IsPrefixUnaryExpression(node) {
		op := node.AsPrefixUnaryExpression().Operator
		if op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken {
			return node.AsPrefixUnaryExpression().Operand
		}
	}
	if ast.IsPostfixUnaryExpression(node) {
		op := node.AsPostfixUnaryExpression().Operator
		if op == ast.KindPlusPlusToken || op == ast.KindMinusMinusToken {
			return node.AsPostfixUnaryExpression().Operand
		}
	}
	if ast.IsDeleteExpression(node) {
		return node.AsDeleteExpression().Expression
	}
	return nil
}

func localNames(root *ast.Node) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	someNode(root, func(node *ast.Node) bool {
		if (ast.IsVariableDeclaration(node) ||
			ast.IsParameterDeclaration(node) ||
			ast.IsBindingElement(node) ||
			ast.IsFunctionDeclaration(node) ||
			ast.IsClassDeclaration(node)) &&
			node.Name() != nil && ast.IsIdentifier(node.Name()) {
			names.Add(node.Name().Text())
		}
		if target := mutationTarget(node); target != nil {
			someNode(target, func(inner *ast.Node) bool {
				if ast.IsIdentifier(inner) {
					names.Add(inner.Text())
				}
				return false
			})
		}
		return false
	})
	return names
}

func readsOnly(expression *ast.Node, loopVariable string, locals *jskit.Set[string]) (usesLoopVariable bool, ok bool) {
	unsafe := someNode(expression, func(node *ast.Node) bool {
		if ast.IsAwaitExpression(node) || ast.IsYieldExpression(node) || ast.IsFunctionLike(node) || mutationTarget(node) != nil {
			return true
		}
		if !ast.IsIdentifier(node) || !isReference(node) {
			return false
		}
		if node.Text() == loopVariable {
			usesLoopVariable = true
		} else if locals.Has(node.Text()) {
			return true
		}
		return false
	})
	return usesLoopVariable, !unsafe
}

func readsOnlyNames(expression *ast.Node, names, locals *jskit.Set[string]) (usesLoopVariable bool, ok bool) {
	unsafe := someNode(expression, func(node *ast.Node) bool {
		if ast.IsAwaitExpression(node) || ast.IsYieldExpression(node) || ast.IsFunctionLike(node) || mutationTarget(node) != nil {
			return true
		}
		if !ast.IsIdentifier(node) || !isReference(node) {
			return false
		}
		if names.Has(node.Text()) {
			usesLoopVariable = true
		} else if locals.Has(node.Text()) {
			return true
		}
		return false
	})
	return usesLoopVariable, !unsafe
}

func receiverRoot(source *ast.SourceFile, expression *ast.Node) string {
	current := expression
	for ast.IsPropertyAccessExpression(current) && current.Expression().Kind != ast.KindThisKeyword {
		current = current.Expression()
	}
	if ast.IsIdentifier(current) || ast.IsPropertyAccessExpression(current) {
		return fixkit.TextOf(source, current)
	}
	return ""
}

// mentions is /(?<![\w$])name(?![\w$])/.test(text). A pattern per name would stay in the jsre cache for good.
func mentions(text, name string) bool {
	for from := 0; from <= len(text)-len(name); from++ {
		found := strings.Index(text[from:], name)
		if found < 0 {
			return false
		}
		from += found
		end := from + len(name)
		if (from == 0 || !isIdentifierByte(text[from-1])) && (end == len(text) || !isIdentifierByte(text[end])) {
			return true
		}
	}
	return false
}

func isIdentifierByte(char byte) bool {
	return char == '$' || char == '_' || '0' <= char && char <= '9' || 'A' <= char && char <= 'Z' || 'a' <= char && char <= 'z'
}

type orderedProps struct {
	keys  []string
	byKey map[string]*ast.Node
}

func (o *orderedProps) get(key string) *ast.Node {
	if o == nil {
		return nil
	}
	return o.byKey[key]
}

func (o *orderedProps) size() int {
	if o == nil {
		return 0
	}
	return len(o.keys)
}

func propertyName(property *ast.Node) (string, bool) {
	name := property.Name()
	if name == nil || ast.IsComputedPropertyName(name) {
		return "", false
	}
	if ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property) {
		return name.Text(), true
	}
	return "", false
}

func plainProperties(object *ast.Node) *orderedProps {
	if object == nil || !ast.IsObjectLiteralExpression(object) {
		return nil
	}
	props := &orderedProps{byKey: make(map[string]*ast.Node)}
	for _, prop := range object.AsObjectLiteralExpression().Properties.Nodes {
		name, ok := propertyName(prop)
		if !ok {
			return nil
		}
		if _, dup := props.byKey[name]; dup {
			return nil
		}
		if !ast.IsPropertyAssignment(prop) && !ast.IsShorthandPropertyAssignment(prop) {
			return nil
		}
		props.keys = append(props.keys, name)
		props.byKey[name] = prop
	}
	return props
}

func propertyValue(property *ast.Node) *ast.Node {
	if ast.IsShorthandPropertyAssignment(property) {
		return property.Name()
	}
	return tsx.Unreparse(property.Initializer())
}

func indentationOf(source *ast.SourceFile, node *ast.Node) string {
	return fixkit.IndentationAt(source.Text(), fixkit.Start(source, node))
}

func singleLineLiteral(source *ast.SourceFile, node *ast.Node) bool {
	if !ast.IsStringLiteral(node) && !ast.IsNoSubstitutionTemplateLiteral(node) {
		return false
	}
	raw := fixkit.TextOf(source, node)
	if len(raw) < 2 {
		return false
	}
	return raw[1:len(raw)-1] == node.Text() && !strings.Contains(node.Text(), "\n")
}

// --- query-loop-names ---

func plural(name string) string {
	if pluralYRe.Test(name) {
		return name[:len(name)-1] + "ies"
	}
	if pluralEsRe.Test(name) {
		return name + "es"
	}
	return name + "s"
}

func capitalized(name string) string {
	if name == "" {
		return ""
	}
	return jskit.ToUpperCase(name[:1]) + name[1:]
}

func camelCase(name string) string {
	return camelCaseRe.Replace(name, func(match *jsre.Match) string {
		if len(match.Groups) > 1 {
			return jskit.ToUpperCase(match.Groups[1])
		}
		return match.Groups[0]
	})
}

func isKeywordOrToken(name string) bool {
	return scanner.StringToToken(name) != ast.KindUnknown
}

func usableName(sourceFile *ast.SourceFile, base string) string {
	if !identifierPatternRe.Test(base) || isKeywordOrToken(base) {
		return ""
	}
	name, ok := fixkit.FreshName(sourceFile, base, nil)
	if !ok {
		return ""
	}
	return name
}

func asConst(sourceFile *ast.SourceFile) string {
	if typeScriptFileRe.Test(sourceFile.FileName()) {
		return " as const"
	}
	return ""
}

func rowsName(sourceFile *ast.SourceFile, base string) string {
	if !identifierPatternRe.Test(base) || isKeywordOrToken(base) {
		return ""
	}
	if name, ok := fixkit.FreshName(sourceFile, base, nil); ok && name == base {
		return base
	}
	name, ok := fixkit.FreshName(sourceFile, "existing"+capitalized(base), nil)
	if !ok {
		return ""
	}
	return name
}
