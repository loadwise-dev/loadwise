// Port of lib/maintainability/analysis/checklist-context.ts.
package architecture

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// fileHookFacts is the value of the TS fileHooks WeakMap. memo and translation are "" when the TS holds undefined (an
// imported local name is never empty).
type fileHookFacts struct {
	memo        string
	translation string
	functions   map[string]bool
}

type translatorBinding struct {
	name     string
	position int
}

// ownerFactsOfBlock is the value of the TS ownerFacts WeakMap. translator is nil when the TS holds undefined.
type ownerFactsOfBlock struct {
	bindings   map[string]bool
	functions  map[string]bool
	translator *translatorBinding
}

// The TS keeps both caches in WeakMaps keyed by AST nodes. Each value is a pure function of its key (the translation
// argument of factsForOwner is fixed by the block's file), so a memo stands in for them.
var fileHooks rule.Memo[*ast.SourceFile, *fileHookFacts]
var ownerFacts rule.Memo[*ast.Node, *ownerFactsOfBlock]

var comparisons = map[ast.Kind]bool{
	ast.KindQuestionQuestionToken:        true,
	ast.KindAmpersandAmpersandToken:      true,
	ast.KindBarBarToken:                  true,
	ast.KindEqualsEqualsEqualsToken:      true,
	ast.KindExclamationEqualsEqualsToken: true,
	ast.KindGreaterThanToken:             true,
	ast.KindLessThanToken:                true,
	ast.KindGreaterThanEqualsToken:       true,
	ast.KindLessThanEqualsToken:          true,
}

func simpleRead(expression *ast.Node) bool {
	node := skipOuter(expression)
	if ast.IsPropertyAccessExpression(node) {
		return simpleRead(node.Expression())
	}
	if ast.IsBinaryExpression(node) {
		binary := node.AsBinaryExpression()
		return comparisons[binary.OperatorToken.Kind] && simpleRead(binary.Left) && simpleRead(binary.Right)
	}
	return ast.IsIdentifier(node) ||
		ast.IsStringLiteralLike(node) ||
		ast.IsNumericLiteral(node) ||
		(ast.IsArrayLiteralExpression(node) && len(node.Elements()) == 0)
}

type optionalElement struct {
	choice *ast.Node
	value  *ast.Node
}

// optionalItem returns nil when the TS returns undefined.
func optionalItem(expression *ast.Node) *optionalElement {
	if !ast.IsSpreadElement(expression) {
		return nil
	}
	choice := skipOuter(expression.Expression())
	if !ast.IsConditionalExpression(choice) {
		return nil
	}
	conditional := choice.AsConditionalExpression()
	whenTrue, whenFalse := skipOuter(conditional.WhenTrue), skipOuter(conditional.WhenFalse)
	if !ast.IsArrayLiteralExpression(whenTrue) || !ast.IsArrayLiteralExpression(whenFalse) {
		return nil
	}
	values := whenFalse.Elements()
	if len(whenTrue.Elements()) > 0 {
		values = whenTrue.Elements()
	}
	if len(whenTrue.Elements())+len(whenFalse.Elements()) == 1 {
		return &optionalElement{choice: choice, value: values[0]}
	}
	return nil
}

func ChecklistContext(body *ast.Node, score int, threshold int) (string, bool) {
	if !ast.IsBlock(body) || len(tsx.Statements(body)) != 1 {
		return "", false
	}
	statement := tsx.Statements(body)[0]
	returns := []*ast.Node{}
	if ast.IsSwitchStatement(statement) && ast.IsIdentifier(statement.Expression()) {
		for _, clause := range statement.AsSwitchStatement().CaseBlock.AsCaseBlock().Clauses.Nodes {
			if ast.IsCaseClause(clause) &&
				!ast.IsStringLiteralLike(clause.Expression()) &&
				!ast.IsNumericLiteral(clause.Expression()) {
				return "", false
			}
			if len(clause.Statements()) != 1 {
				return "", false
			}
			returns = append(returns, clause.Statements()[0])
		}
	} else {
		returns = append(returns, statement)
	}
	reads := 0
	for _, result := range returns {
		if !ast.IsReturnStatement(result) || result.Expression() == nil || !ast.IsArrayLiteralExpression(result.Expression()) {
			return "", false
		}
		for _, element := range result.Expression().Elements() {
			optional := optionalItem(element)
			if optional == nil || !ast.IsStringLiteralLike(optional.value) {
				return "", false
			}
			if simpleRead(optional.choice.AsConditionalExpression().Condition) {
				reads++
			}
		}
	}
	// Opaque predicates keep their full score. Never hide a function whose remaining decisions reach
	// the threshold.
	if reads >= threshold-1 && score-reads < threshold && reads*2 > score {
		return "Most decisions select optional literal messages using simple field checks in a flat checklist.", true
	}
	return "", false
}

// hookImport returns ok=false when the TS returns undefined.
func hookImport(sourceFile *ast.SourceFile, moduleName string, exportedName string) (string, bool) {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(statement) || !ast.IsStringLiteral(statement.ModuleSpecifier()) {
			continue
		}
		importClause := statement.ImportClause()
		var bindings *ast.Node
		if importClause != nil {
			bindings = importClause.AsImportClause().NamedBindings
		}
		if statement.ModuleSpecifier().Text() != moduleName ||
			(importClause != nil && importClause.IsTypeOnly()) ||
			bindings == nil ||
			!ast.IsNamedImports(bindings) {
			continue
		}
		for _, binding := range bindings.Elements() {
			if !binding.IsTypeOnly() && binding.PropertyNameOrName().Text() == exportedName {
				return binding.Name().Text(), true
			}
		}
	}
	return "", false
}

// translationFromDeclaration returns ok=false when the TS returns undefined.
func translationFromDeclaration(declaration *ast.Node, hookName string) (string, bool) {
	name, initializer := declaration.Name(), declaration.Initializer()
	if !ast.IsObjectBindingPattern(name) || initializer == nil || !ast.IsCallExpression(initializer) {
		return "", false
	}
	callee := tsx.Unreparse(initializer.Expression())
	if !ast.IsIdentifier(callee) || callee.Text() != hookName {
		return "", false
	}
	for _, binding := range name.Elements() {
		key := binding.PropertyNameOrName()
		element := binding.AsBindingElement()
		if ast.IsIdentifier(binding.Name()) &&
			element.Initializer == nil &&
			element.DotDotDotToken == nil &&
			ast.IsIdentifier(key) &&
			key.Text() == "t" {
			return binding.Name().Text(), true
		}
	}
	return "", false
}

func translationBinding(block *ast.Node, hookName string) *translatorBinding {
	for _, statement := range tsx.Statements(block) {
		if !ast.IsVariableStatement(statement) ||
			statement.AsVariableStatement().DeclarationList.LoadFlags()&ast.NodeFlagsConst != ast.NodeFlagsConst {
			continue
		}
		for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
			if translator, ok := translationFromDeclaration(declaration, hookName); ok {
				return &translatorBinding{name: translator, position: statement.Pos()}
			}
		}
	}
	return nil
}

// enclosingMemoStatement returns nil when the TS returns undefined.
func enclosingMemoStatement(memo *ast.Node) *ast.Node {
	parent := tsx.Parent(memo)
	if ast.IsReturnStatement(parent) {
		return parent
	}
	if !ast.IsVariableDeclaration(parent) || !ast.IsIdentifier(parent.Name()) {
		return nil
	}
	declarations := parent.Parent
	if !ast.IsVariableDeclarationList(declarations) ||
		len(declarations.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		declarations.LoadFlags()&ast.NodeFlagsConst != ast.NodeFlagsConst {
		return nil
	}
	statement := declarations.Parent
	if !ast.IsVariableStatement(statement) || !ast.IsBlock(statement.Parent) {
		return nil
	}
	statements := tsx.Statements(statement.Parent)
	if len(statements) < 2 || statements[len(statements)-2] != statement {
		return nil
	}
	next := statements[len(statements)-1]
	if !ast.IsReturnStatement(next) {
		return nil
	}
	if returned := tsx.Unreparse(next.Expression()); returned != nil && ast.IsIdentifier(returned) && returned.Text() == parent.Name().Text() {
		return statement
	}
	return nil
}

func callableBinding(node *ast.Node) bool {
	parent := tsx.Parent(node)
	if ast.IsFunctionDeclaration(parent) || ast.IsFunctionExpression(parent) {
		return true
	}
	if !ast.IsVariableDeclaration(parent) && !ast.IsParameterDeclaration(parent) {
		return false
	}
	declaredType := tsx.DeclaredType(parent)
	if declaredType != nil &&
		(ast.IsFunctionTypeNode(declaredType) ||
			(ast.IsTypeLiteralNode(declaredType) && anyNode(declaredType.Members(), ast.IsCallSignatureDeclaration))) {
		return true
	}
	if parent.Initializer() == nil {
		return false
	}
	value := skipOuter(parent.Initializer())
	return ast.IsArrowFunction(value) || ast.IsFunctionExpression(value)
}

func factsForOwner(block *ast.Node, translation string) *ownerFactsOfBlock {
	return ownerFacts.Get(block, func() *ownerFactsOfBlock {
		bindings := map[string]bool{}
		functions := map[string]bool{}
		maintanalysis.WalkNodes(block.Parent, func(node *ast.Node) {
			if !ast.IsIdentifier(node) {
				return
			}
			if IntroducesBinding(node) || ast.IsEnumDeclaration(node.Parent) || ast.IsModuleDeclaration(node.Parent) {
				bindings[node.Text()] = true
			}
			if callableBinding(node) && IntroducesBinding(node) {
				functions[node.Text()] = true
			}
		})
		return &ownerFactsOfBlock{bindings: bindings, functions: functions, translator: translationBinding(block, translation)}
	})
}

func hooksForFile(sourceFile *ast.SourceFile) *fileHookFacts {
	return fileHooks.Get(sourceFile, func() *fileHookFacts {
		functions := map[string]bool{}
		for _, statement := range tsx.Statements(sourceFile.AsNode()) {
			if ast.IsFunctionDeclaration(statement) && statement.Name() != nil {
				functions[statement.Name().Text()] = true
			}
			if !ast.IsVariableStatement(statement) {
				continue
			}
			for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				if ast.IsIdentifier(declaration.Name()) && callableBinding(declaration.Name()) {
					functions[declaration.Name().Text()] = true
				}
			}
		}
		memo, _ := hookImport(sourceFile, "react", "useMemo")
		translation, _ := hookImport(sourceFile, "react-i18next", "useTranslation")
		return &fileHookFacts{memo: memo, translation: translation, functions: functions}
	})
}

type translatorContext struct {
	dependencies map[string]bool
	isFunction   func(name string) bool
	translator   string
}

// This shape keeps lexical provenance local: the callback and translation binding are
// inside a single module-level function, with no intervening function or variable binding.
// enclosingTranslator returns nil when the TS returns undefined.
func enclosingTranslator(callback *ast.Node) *translatorContext {
	memo := tsx.Parent(callback)
	if !ast.IsCallExpression(memo) || !ast.IsIdentifier(tsx.Unreparse(memo.Expression())) {
		return nil
	}
	memoName := tsx.Unreparse(memo.Expression()).Text()
	memoArguments := tsx.Arguments(memo)
	if len(memoArguments) == 0 || tsx.Unreparse(memoArguments[0]) != callback {
		return nil
	}
	statement := enclosingMemoStatement(memo)
	if statement == nil || !ast.IsBlock(statement.Parent) {
		return nil
	}
	block := statement.Parent
	owner := block.Parent
	if !ast.IsFunctionDeclaration(owner) && !ast.IsFunctionExpression(owner) && !ast.IsArrowFunction(owner) {
		return nil
	}
	parent := tsx.Parent(owner)
	var declarationStatement *ast.Node
	if ast.IsVariableDeclaration(parent) {
		declarationStatement = parent.Parent.Parent
	}
	if !ast.IsSourceFile(parent) &&
		!(declarationStatement != nil &&
			ast.IsVariableStatement(declarationStatement) &&
			ast.IsSourceFile(declarationStatement.Parent)) {
		return nil
	}
	hooks := hooksForFile(ast.GetSourceFileOfNode(owner))
	if hooks.memo != memoName || hooks.translation == "" {
		return nil
	}
	facts := factsForOwner(block, hooks.translation)
	bindings, functions, translator := facts.bindings, facts.functions, facts.translator
	if bindings[hooks.memo] ||
		bindings[hooks.translation] ||
		translator == nil ||
		translator.position >= statement.Pos() {
		return nil
	}
	if len(memoArguments) < 2 {
		return nil
	}
	deps := memoArguments[1]
	if !ast.IsArrayLiteralExpression(deps) {
		return nil
	}
	dependencies := map[string]bool{}
	for _, item := range deps.Elements() {
		if ast.IsIdentifier(item) {
			dependencies[item.Text()] = true
		}
	}
	isFunction := func(name string) bool {
		return functions[name] || (!bindings[name] && hooks.functions[name])
	}
	if dependencies[translator.name] {
		return &translatorContext{dependencies: dependencies, isFunction: isFunction, translator: translator.name}
	}
	return nil
}

func permissionFlags(expression *ast.Node, dependencies map[string]bool, isFunction func(name string) bool) bool {
	pending := []*ast.Node{expression}
	for len(pending) > 0 {
		operand := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		node := skipOuter(operand)
		if ast.IsIdentifier(node) {
			if !dependencies[node.Text()] || isFunction(node.Text()) {
				return false
			}
			continue
		}
		if !ast.IsBinaryExpression(node) || node.AsBinaryExpression().OperatorToken.Kind != ast.KindAmpersandAmpersandToken {
			return false
		}
		pending = append(pending, node.AsBinaryExpression().Right, node.AsBinaryExpression().Left)
	}
	return true
}

// field returns nil when the TS returns undefined.
func field(row *ast.Node, name string) *ast.Node {
	for _, property := range row.Properties() {
		if ast.IsPropertyAssignment(property) && ast.IsIdentifier(property.Name()) && property.Name().Text() == name {
			return property.Initializer()
		}
	}
	return nil
}

// staticRoute returns "literal", "translated", or "" when the TS returns undefined.
func staticRoute(value *ast.Node, translator string) string {
	if !ast.IsObjectLiteralExpression(value) || len(value.Properties()) != 2 {
		return ""
	}
	to := field(value, "to")
	label := field(value, "label")
	if to == nil || !ast.IsStringLiteralLike(to) || len(to.Text()) == 0 || to.Text()[0] != '/' || label == nil {
		return ""
	}
	if ast.IsStringLiteralLike(label) {
		return "literal"
	}
	if ast.IsCallExpression(label) {
		callee := tsx.Unreparse(label.Expression())
		arguments := tsx.Arguments(label)
		if ast.IsIdentifier(callee) &&
			callee.Text() == translator &&
			len(arguments) > 0 &&
			!anyNode(arguments, func(argument *ast.Node) bool { return !ast.IsStringLiteralLike(argument) }) {
			return "translated"
		}
	}
	return ""
}

func RouteTableContext(body *ast.Node, score int) (string, bool) {
	if !ast.IsArrayLiteralExpression(body) || len(body.Elements()) != score-1 || len(body.Elements()) == 0 {
		return "", false
	}
	callback := tsx.Parent(body)
	if !ast.IsArrowFunction(callback) || len(tsx.Parameters(callback)) != 0 {
		return "", false
	}
	context := enclosingTranslator(callback)
	if context == nil {
		return "", false
	}
	hasTranslation := false
	for _, element := range body.Elements() {
		optional := optionalItem(element)
		if optional == nil || !permissionFlags(optional.choice.AsConditionalExpression().Condition, context.dependencies, context.isFunction) {
			return "", false
		}
		route := staticRoute(optional.value, context.translator)
		if route == "" {
			return "", false
		}
		if route == "translated" {
			hasTranslation = true
		}
	}
	if hasTranslation {
		return "This memoized table includes static routes conditionally, with labels from a translation hook.", true
	}
	return "", false
}
