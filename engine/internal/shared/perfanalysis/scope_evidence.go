// Port of lib/performance/analysis/scope-evidence.ts.
package perfanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ScopePolicy is lib/shared/types.ts ScopePolicy as scope-evidence reads it: `field` plus the `from` and `export`
// settings.
type ScopePolicy struct {
	Field  string
	From   string
	Export string
}

// ImportedMemberOf is the `{ from, exported }` result of importedMember.
type ImportedMemberOf struct {
	From     string
	Exported string
}

// ScopeEvidenceHelpers is the object scopeEvidence() returns; each TS member is a method.
type ScopeEvidenceHelpers struct{}

// ScopeEvidence returns the helper set.
func ScopeEvidence() ScopeEvidenceHelpers {
	return ScopeEvidenceHelpers{}
}

// Plain is `plain(node)`: strips parentheses and `satisfies`.
func (ScopeEvidenceHelpers) Plain(node *ast.Node) *ast.Node {
	return plain(node)
}

func plain(node *ast.Node) *ast.Node {
	// A JSDoc cast of a JavaScript file is a parenthesized expression to TypeScript.
	node = tsx.Unreparse(node)
	for node != nil && (ast.IsParenthesizedExpression(node) || ast.IsSatisfiesExpression(node)) {
		node = tsx.Unreparse(node.Expression())
	}
	return node
}

// Fields is `fields(expression)`; nil when the TS returns undefined.
func (ScopeEvidenceHelpers) Fields(expression *ast.Node) *jskit.Map[string, *ast.Node] {
	return scopeFields(expression)
}

func scopeFields(expression *ast.Node) *jskit.Map[string, *ast.Node] {
	node := plain(expression)
	if node == nil || !ast.IsObjectLiteralExpression(node) {
		return nil
	}
	values := jskit.NewMap[string, *ast.Node]()
	for _, property := range node.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		name := property.Name()
		if !ast.IsIdentifier(name) && !ast.IsStringLiteral(name) {
			return nil
		}
		if values.Has(name.Text()) || name.Text() == "__proto__" {
			return nil
		}
		if ast.IsPropertyAssignment(property) {
			values.Set(name.Text(), tsx.Unreparse(property.Initializer()))
		} else {
			values.Set(name.Text(), name)
		}
	}
	return values
}

// Scalar is `scalar(type, nullable)`.
func (ScopeEvidenceHelpers) Scalar(typ *checker.Type, nullable bool) bool {
	return scalar(typ, nullable)
}

func scalar(typ *checker.Type, nullable bool) bool {
	// `types` is read only on unions and intersections; other native types cannot answer it.
	if typ.IsUnion() {
		members := typ.Types()
		if len(members) == 0 {
			return false
		}
		for _, member := range members {
			if !scalar(member, nullable) {
				return false
			}
		}
		return true
	}
	// A branded primitive is still its underlying scalar at runtime.
	if typ.Flags()&checker.TypeFlagsIntersection != 0 {
		for _, member := range typ.Types() {
			if scalar(member, nullable) {
				return true
			}
		}
		return false
	}
	flags := checker.TypeFlagsStringLike | checker.TypeFlagsNumberLike | checker.TypeFlagsBigIntLike | checker.TypeFlagsBooleanLike
	if nullable {
		flags |= checker.TypeFlagsNull | checker.TypeFlagsUndefined
	}
	return typ.Flags()&flags != 0
}

// ImportedMember is `importedMember(target, checker)`; nil when undefined.
func (ScopeEvidenceHelpers) ImportedMember(target *ast.Node, typeChecker *checker.Checker) *ImportedMemberOf {
	return importedMember(target, typeChecker)
}

func importedMember(target *ast.Node, typeChecker *checker.Checker) *ImportedMemberOf {
	callee := plain(target)
	qualified := ast.IsPropertyAccessExpression(callee)
	if qualified && ast.IsOptionalChain(callee) {
		return nil
	}
	identifier := callee
	if qualified {
		identifier = callee.Expression()
	}
	if !ast.IsIdentifier(identifier) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(identifier)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return nil
	}
	binding := symbol.Declarations[0]
	statement := ast.FindAncestor(binding, func(node *ast.Node) bool { return ast.IsImportDeclaration(node) })
	if statement == nil {
		return nil
	}
	if clause := statement.ImportClause(); clause != nil && clause.IsTypeOnly() {
		return nil
	}
	if !ast.IsStringLiteral(statement.ModuleSpecifier()) || binding.IsTypeOnly() {
		return nil
	}
	exported := ""
	if qualified && ast.IsNamespaceImport(binding) {
		exported = callee.Name().Text()
	}
	if !qualified && ast.IsImportClause(binding) {
		exported = "default"
	}
	if !qualified && ast.IsImportSpecifier(binding) {
		exported = binding.PropertyNameOrName().Text()
	}
	if exported == "" {
		return nil
	}
	return &ImportedMemberOf{From: statement.ModuleSpecifier().Text(), Exported: exported}
}

// TrustedValue is `trustedValue(expression, scope, checker)`.
func (ScopeEvidenceHelpers) TrustedValue(expression *ast.Node, scope ScopePolicy, typeChecker *checker.Checker) bool {
	return trustedValue(expression, scope, typeChecker)
}

func trustedValue(expression *ast.Node, scope ScopePolicy, typeChecker *checker.Checker) bool {
	node := plain(expression)
	visited := map[*ast.Node]bool{}
	for node != nil {
		if !scalar(typeChecker.GetTypeAtLocation(node), false) {
			return false
		}
		if ast.IsIdentifier(node) {
			var symbol *ast.Symbol
			if parent := tsx.Parent(node); ast.IsShorthandPropertyAssignment(parent) {
				symbol = typeChecker.GetShorthandAssignmentValueSymbol(parent)
			} else {
				symbol = typeChecker.GetSymbolAtLocation(node)
			}
			declaration := symbolDeclaration(symbol)
			if declaration == nil || !ast.IsVariableDeclaration(declaration) || visited[declaration] ||
				declaration.Parent.Flags&ast.NodeFlagsConst == 0 {
				return false
			}
			visited[declaration] = true
			node = plain(declaration.Initializer())
			continue
		}
		if ast.IsAwaitExpression(node) {
			node = plain(node.Expression())
		}
		if !ast.IsCallExpression(node) || ast.IsOptionalChain(node) {
			return false
		}
		imported := importedMember(node.Expression(), typeChecker)
		return imported != nil && imported.From == scope.From && imported.Exported == scope.Export
	}
	return false
}

// ScopeFixEvidence is `scopeFixEvidence(site, scope, checker)`: the verified scope field, or ("", false). A generated
// filter must read the trusted binding visible at this exact query, after initialization.
func (ScopeEvidenceHelpers) ScopeFixEvidence(site *ast.Node, scope ScopePolicy, typeChecker *checker.Checker) (verifiedScopeField string, ok bool) {
	symbol := typeChecker.ResolveName(scope.Field, site, ast.SymbolFlagsValue, true)
	var declaration *ast.Node
	if symbol != nil {
		declaration = symbol.ValueDeclaration
	}
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return "", false
	}
	statement := declaration.Parent.Parent
	if !ast.IsVariableStatement(statement) || statement.End() > tsx.Start(ast.GetSourceFileOfNode(site), site) {
		return "", false
	}
	enclosing := ast.FindAncestor(site, func(node *ast.Node) bool { return node == statement.Parent || ast.IsFunctionLike(node) })
	if enclosing != statement.Parent || !trustedValue(declaration.Name(), scope, typeChecker) {
		return "", false
	}
	return scope.Field, true
}

// ScopedData is `scopedData(expression, scope, checker, creating, allowPrismaSet = true)`.
func (ScopeEvidenceHelpers) ScopedData(expression *ast.Node, scope ScopePolicy, typeChecker *checker.Checker, creating bool, allowPrismaSet bool) bool {
	data := scopeFields(expression)
	if data == nil || (creating && !data.Has(scope.Field)) {
		return false
	}
	for _, field := range data.Keys() {
		value, _ := data.Get(field)
		node := plain(value)
		if field == scope.Field {
			assignment := scopeFields(value)
			var setValue *ast.Node
			if assignment != nil && assignment.Len() == 1 {
				setValue, _ = assignment.Get("set")
			}
			if !trustedValue(value, scope, typeChecker) &&
				!(!creating && allowPrismaSet && setValue != nil && trustedValue(setValue, scope, typeChecker)) {
				return false
			}
		} else if ast.IsObjectLiteralExpression(node) || ast.IsArrayLiteralExpression(node) || ast.IsAsExpression(node) ||
			node.Kind == ast.KindTypeAssertionExpression || !scalar(typeChecker.GetTypeAtLocation(value), true) {
			// A nested Prisma relation write can change ownership through another model.
			return false
		}
	}
	return true
}

// ScopeFixDetails is the `{ verifiedScopeField }` details of scopeFixEvidence, nil for undefined.
func ScopeFixDetails(site *ast.Node, scope ScopePolicy, typeChecker *checker.Checker) *rule.Object {
	verifiedScopeField, found := ScopeEvidence().ScopeFixEvidence(site, scope, typeChecker)
	if !found {
		return nil
	}
	return rule.NewObject().Set("verifiedScopeField", verifiedScopeField)
}
