// Port of lib/performance/datastores/pg-fragments.ts.
package requestnode

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Bounds apply only to attempts to prove a fragment fixed. An inconclusive proof keeps the
// diagnostic.
const (
	maxExpressionNodes  = 160
	maxFoldedCharacters = 4096
	maxScopeNodes       = 12000
)

const scalarFlags = checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBooleanLike

var cryptoModules = []string{"crypto", "node:crypto"}

// FixedFragment is the FixedFragment type: the exact text of a fixed fragment, or (WithoutText) the marker for other
// code-owned values that have no exact string.
type FixedFragment struct {
	Text        string
	WithoutText bool
}

func fixedWithoutText() *FixedFragment {
	return &FixedFragment{WithoutText: true}
}

// fragmentAnalysis holds what the TypeScript keeps in the module-level WeakMaps `scopeIdentifiers` and `escapeChecks`.
// Go has no per-node state to hang them on, so they live as long as the program the checker belongs to.
type fragmentAnalysis struct {
	checker *checker.Checker
	// scopeIdentifiers: a nil value is a cached `undefined`.
	scopeIdentifiers map[*ast.Node]map[string][]*ast.Node
	escapeChecks     map[*ast.Node]bool
}

var fragmentAnalysisKey = rule.NewKey[*fragmentAnalysis]("requestnode.fragmentAnalysis")

func (analysis *fragmentAnalysis) identifiersIn(scope *ast.Node) map[string][]*ast.Node {
	if known, ok := analysis.scopeIdentifiers[scope]; ok {
		return known
	}
	byName := map[string][]*ast.Node{}
	pending := []*ast.Node{scope}
	visited := 0
	for len(pending) > 0 {
		visited++
		if visited > maxScopeNodes {
			break
		}
		node := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ast.IsIdentifier(node) {
			byName[node.Text()] = append(byName[node.Text()], node)
		}
		tsx.ForEachChild(node, func(child *ast.Node) {
			pending = append(pending, child)
		})
	}
	if len(pending) > 0 {
		byName = nil
	}
	analysis.scopeIdentifiers[scope] = byName
	return byName
}

// argumentsForPrivateParameter returns nil where TypeScript returns undefined.
func (analysis *fragmentAnalysis) argumentsForPrivateParameter(parameter *ast.Node) []*ast.Node {
	function := tsx.Parent(parameter)
	// Only a block-local function has a closed set of callers without a module export analysis.
	if !ast.IsFunctionDeclaration(function) ||
		function.Name() == nil ||
		!ast.IsBlock(function.Parent) ||
		tsx.FindAncestor(function.Parent, ast.IsFunctionLike) == nil ||
		!ast.IsIdentifier(parameter.Name()) ||
		parameter.AsParameterDeclaration().DotDotDotToken != nil ||
		function.Body() == nil {
		return nil
	}
	names := analysis.identifiersIn(function.Parent)
	if names == nil {
		return nil
	}
	if _, hasEval := names["eval"]; hasEval {
		return nil
	}
	if _, hasArguments := names["arguments"]; hasArguments {
		return nil
	}
	// A later parameter's default can overwrite an earlier argument before the body starts.
	for _, use := range names[parameter.Name().Text()] {
		if use.Pos() >= function.Pos() && use.End() <= function.End() && ast.IsAssignmentTarget(sharedmisc.OutermostExpression(use)) {
			return nil
		}
	}
	index := slices.Index(tsx.Parameters(function), parameter)
	var values []*ast.Node
	for _, use := range names[function.Name().Text()] {
		if use == function.Name() {
			continue
		}
		reference := sharedmisc.OutermostExpression(use)
		call := tsx.Parent(reference)
		if !ast.IsCallExpression(call) || expressionOf(call) != reference {
			return nil
		}
		arguments := tsx.Arguments(call)
		if index < 0 || index >= len(arguments) {
			return nil
		}
		for _, argument := range arguments[:index+1] {
			if ast.IsSpreadElement(argument) {
				return nil
			}
		}
		values = append(values, arguments[index])
	}
	if len(values) > 0 {
		return values
	}
	return nil
}

func fixedLiteral(node *ast.Node) bool {
	if ast.IsPrefixUnaryExpression(node) {
		prefix := node.AsPrefixUnaryExpression()
		if prefix.Operator == ast.KindMinusToken || prefix.Operator == ast.KindPlusToken {
			return ast.IsNumericLiteral(prefix.Operand) || prefix.Operand.Kind == ast.KindBigIntLiteral
		}
	}
	return ast.IsNumericLiteral(node) ||
		node.Kind == ast.KindBigIntLiteral ||
		node.Kind == ast.KindTrueKeyword ||
		node.Kind == ast.KindFalseKeyword ||
		node.Kind == ast.KindNullKeyword
}

func (analysis *fragmentAnalysis) valueDeclaration(identifier *ast.Node) *ast.Node {
	var symbol *ast.Symbol
	if parent := tsx.Parent(identifier); ast.IsShorthandPropertyAssignment(parent) {
		symbol = analysis.checker.GetShorthandAssignmentValueSymbol(parent)
	} else {
		symbol = analysis.checker.GetSymbolAtLocation(identifier)
	}
	if symbol == nil {
		return nil
	}
	if symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = analysis.checker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return nil
	}
	return symbol.ValueDeclaration
}

func constValue(binding *ast.Node) *ast.Node {
	if binding != nil &&
		ast.IsVariableDeclaration(binding) &&
		binding.Parent.Flags&ast.NodeFlagsConst != 0 &&
		ast.IsIdentifier(binding.Name()) &&
		binding.Initializer() != nil &&
		!ast.GetSourceFileOfNode(binding).IsDeclarationFile {
		return skipOuterExpressions(binding.Initializer())
	}
	return nil
}

// isOnlyReadByProperty: the object is only read through property accesses that yield scalars (or aliases that are
// themselves such), so no other code can pass it to a function that rewrites its properties or assign into it.
func (analysis *fragmentAnalysis) isOnlyReadByProperty(declaration *ast.Node, depth int) bool {
	if known, ok := analysis.escapeChecks[declaration]; ok {
		return known
	}
	analysis.escapeChecks[declaration] = false
	if depth > 4 {
		return false
	}
	safe := true
	hasName := ast.IsIdentifier(declaration.Name())
	declaredName := ""
	if hasName {
		declaredName = declaration.Name().Text()
	}
	var scan func(node *ast.Node)
	scan = func(node *ast.Node) {
		if !safe {
			return
		}
		if ast.IsIdentifier(node) && node != declaration.Name() && hasName && node.Text() == declaredName {
			if analysis.valueDeclaration(node) == declaration {
				safe = analysis.isSafeReference(node, depth)
			}
		}
		tsx.ForEachChild(node, scan)
	}
	scan(ast.GetSourceFileOfNode(declaration).AsNode())
	analysis.escapeChecks[declaration] = safe
	return safe
}

func (analysis *fragmentAnalysis) isSafeReference(identifier *ast.Node, depth int) bool {
	access := identifier
	for {
		parent := tsx.Parent(access)
		if (ast.IsPropertyAccessExpression(parent) || ast.IsElementAccessExpression(parent)) && expressionOf(parent) == access {
			access = parent
			continue
		}
		break
	}
	if access == identifier {
		return false
	}
	use := tsx.Parent(access)
	if ast.IsVariableDeclaration(use) && tsx.Unreparse(use.Initializer()) == access && ast.IsIdentifier(use.Name()) {
		return analysis.isOnlyReadByProperty(use, depth+1)
	}
	if ast.IsBinaryExpression(use) && use.AsBinaryExpression().Left == access && use.AsBinaryExpression().OperatorToken.Kind >= ast.KindFirstAssignment {
		return false
	}
	if ast.IsDeleteExpression(use) || ast.IsPrefixUnaryExpression(use) || ast.IsPostfixUnaryExpression(use) {
		return false
	}
	// Storing a read in an object literal (a report field) hands out no mutable handle to a function.
	if ast.IsPropertyAssignment(use) {
		return true
	}
	accessType := analysis.checker.GetTypeAtLocation(access)
	return accessType != nil && accessType.Flags()&scalarFlags != 0
}

// constantObject: properties of a const object literal are code-owned: `const SIZES = { S: { users: 20 } };
// SIZES.S.users`. Nil where TypeScript returns undefined.
func (analysis *fragmentAnalysis) constantObject(expression *ast.Node, depth int) *ast.Node {
	if depth > 6 {
		return nil
	}
	value := skipOuterExpressions(expression)
	if ast.IsObjectLiteralExpression(value) {
		return value
	}
	if ast.IsIdentifier(value) {
		declaration := analysis.valueDeclaration(value)
		initializer := constValue(declaration)
		// References in other files cannot be checked for writes.
		if declaration == nil || !ast.IsVariableDeclaration(declaration) || initializer == nil {
			return nil
		}
		if ast.GetSourceFileOfNode(declaration) != ast.GetSourceFileOfNode(value) {
			return nil
		}
		if analysis.isOnlyReadByProperty(declaration, 0) {
			return analysis.constantObject(initializer, depth+1)
		}
		return nil
	}
	if ast.IsPropertyAccessExpression(value) || ast.IsElementAccessExpression(value) {
		property := analysis.constantProperty(value, depth+1)
		if property == nil {
			return nil
		}
		return analysis.constantObject(property, depth+1)
	}
	return nil
}

func (analysis *fragmentAnalysis) constantProperty(node *ast.Node, depth int) *ast.Node {
	object := analysis.constantObject(expressionOf(node), depth)
	if object == nil {
		return nil
	}
	var name string
	if ast.IsPropertyAccessExpression(node) {
		name = node.Name().Text()
	} else if argument := node.AsElementAccessExpression().ArgumentExpression; ast.IsStringLiteralLike(argument) || ast.IsNumericLiteral(argument) {
		name = argument.Text()
	} else {
		return nil
	}
	var found *ast.Node
	for _, property := range object.Properties() {
		// A spread or computed key can override the property with an unknown value.
		if property.Name() == nil || ast.IsComputedPropertyName(property.Name()) {
			return nil
		}
		if property.Name().Text() == name {
			found = nil
			if ast.IsPropertyAssignment(property) {
				found = property.Initializer()
			}
		}
	}
	return found
}

func (analysis *fragmentAnalysis) importedFromCrypto(identifier *ast.Node) bool {
	symbol := analysis.checker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 || !ast.IsImportSpecifier(symbol.Declarations[0]) {
		return false
	}
	specifier := symbol.Declarations[0].Parent.Parent.Parent.ModuleSpecifier()
	return ast.IsStringLiteral(specifier) && slices.Contains(cryptoModules, specifier.Text())
}

// isRandomIdentifierText: randomUUID() and randomBytes(n).toString('hex') produce only [0-9a-f-], so they cannot change
// the SQL grammar.
func (analysis *fragmentAnalysis) isRandomIdentifierText(node *ast.Node) bool {
	if !ast.IsCallExpression(node) {
		return false
	}
	callee := skipOuterExpressions(node.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text() == "randomUUID" && analysis.importedFromCrypto(callee)
	}
	if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "toString" {
		return false
	}
	encoding := astkit.Argument(node, 0)
	source := skipOuterExpressions(callee.Expression())
	return encoding != nil &&
		ast.IsStringLiteralLike(encoding) &&
		encoding.Text() == "hex" &&
		ast.IsCallExpression(source) &&
		ast.IsIdentifier(expressionOf(source)) &&
		expressionOf(source).Text() == "randomBytes" &&
		analysis.importedFromCrypto(expressionOf(source))
}

func isFixedText(fragment *FixedFragment) bool {
	return !fragment.WithoutText
}

func concatenate(left *FixedFragment, right *FixedFragment) *FixedFragment {
	if left == nil || right == nil {
		return nil
	}
	if isFixedText(left) && isFixedText(right) && jskit.Length(left.Text)+jskit.Length(right.Text) <= maxFoldedCharacters {
		return &FixedFragment{Text: left.Text + right.Text}
	}
	return fixedWithoutText()
}

func alternatives(left *FixedFragment, right *FixedFragment) *FixedFragment {
	if left == nil || right == nil {
		return nil
	}
	if left.WithoutText == right.WithoutText && (left.WithoutText || left.Text == right.Text) {
		return left
	}
	return fixedWithoutText()
}

// AnalyzeFragment is analyzeFragment: exact text when possible, a marker for other code-owned values, or nil for an
// unknown source.
func AnalyzeFragment(expression *ast.Node, typeChecker *checker.Checker) *FixedFragment {
	analysis := fragmentAnalysisKey.InChecker(typeChecker, func() *fragmentAnalysis {
		return &fragmentAnalysis{
			checker:          typeChecker,
			scopeIdentifiers: map[*ast.Node]map[string][]*ast.Node{},
			escapeChecks:     map[*ast.Node]bool{},
		}
	})
	remaining := maxExpressionNodes
	// loadwise-reviewed high-branch-complexity -- One recursive evaluator that dispatches on the node kind and shares a single node budget (`remaining`) and bound-parameter map through its closure; splitting the kinds apart would scatter that shared state and the order-sensitive fallthrough.
	var fixed func(node *ast.Node, bound map[*ast.Node]*FixedFragment) *FixedFragment
	fixed = func(node *ast.Node, bound map[*ast.Node]*FixedFragment) *FixedFragment {
		remaining--
		if remaining < 0 {
			return nil
		}
		node = skipOuterExpressions(node)
		if ast.IsStringLiteralLike(node) {
			if jskit.Length(node.Text()) <= maxFoldedCharacters {
				return &FixedFragment{Text: node.Text()}
			}
			return fixedWithoutText()
		}
		if fixedLiteral(node) {
			return fixedWithoutText()
		}
		if ast.IsTemplateExpression(node) {
			template := node.AsTemplateExpression()
			text := &FixedFragment{Text: template.Head.Text()}
			for _, span := range template.TemplateSpans.Nodes {
				templateSpan := span.AsTemplateSpan()
				text = concatenate(concatenate(text, fixed(templateSpan.Expression, bound)), &FixedFragment{Text: templateSpan.Literal.Text()})
				if text == nil {
					return nil
				}
			}
			return text
		}
		if ast.IsBinaryExpression(node) && node.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
			binary := node.AsBinaryExpression()
			left := fixed(binary.Left, bound)
			if left == nil {
				return nil
			}
			return concatenate(left, fixed(binary.Right, bound))
		}
		if ast.IsConditionalExpression(node) {
			conditional := node.AsConditionalExpression()
			// A formatter condition can overwrite its parameter before the selected arm uses it.
			if len(bound) > 0 && fixed(conditional.Condition, bound) == nil {
				return nil
			}
			return alternatives(fixed(conditional.WhenTrue, bound), fixed(conditional.WhenFalse, bound))
		}
		if ast.IsIdentifier(node) {
			binding := analysis.valueDeclaration(node)
			if binding != nil && binding.Kind == ast.KindParameter {
				if value, ok := bound[binding]; ok {
					return value
				}
				values := analysis.argumentsForPrivateParameter(binding)
				if values == nil {
					return nil
				}
				text := fixed(values[0], bound)
				for index := 1; index < len(values) && text != nil; index++ {
					text = alternatives(text, fixed(values[index], bound))
				}
				return text
			}
			value := constValue(binding)
			if value == nil {
				return nil
			}
			return fixed(value, bound)
		}
		if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
			property := analysis.constantProperty(node, 0)
			if property == nil {
				return nil
			}
			return fixed(property, bound)
		}
		if analysis.isRandomIdentifierText(node) {
			return fixedWithoutText()
		}
		if !ast.IsCallExpression(node) || !ast.IsIdentifier(expressionOf(node)) {
			return nil
		}
		function := constValue(analysis.valueDeclaration(expressionOf(node)))
		if function == nil || !ast.IsArrowFunction(function) || ast.IsBlock(function.Body()) ||
			ast.HasSyntacticModifier(function, ast.ModifierFlagsAsync) {
			return nil
		}
		parameters := tsx.Parameters(function)
		arguments := tsx.Arguments(node)
		if len(parameters) != len(arguments) {
			return nil
		}
		for _, parameter := range parameters {
			if !ast.IsIdentifier(parameter.Name()) || parameter.AsParameterDeclaration().DotDotDotToken != nil || parameter.Initializer() != nil {
				return nil
			}
		}
		argumentsByParameter := make(map[*ast.Node]*FixedFragment, len(bound)+len(arguments))
		for parameter, value := range bound {
			argumentsByParameter[parameter] = value
		}
		for index, argument := range arguments {
			value := fixed(argument, bound)
			if value == nil {
				return nil
			}
			argumentsByParameter[parameters[index]] = value
		}
		return fixed(function.Body(), argumentsByParameter)
	}
	return fixed(expression, map[*ast.Node]*FixedFragment{})
}
