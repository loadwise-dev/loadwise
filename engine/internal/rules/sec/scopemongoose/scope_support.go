// Shared glue of the scope policies of this unit: the pieces the TypeScript files each get from module-level
// destructuring (`const { plain, ... } = scopeEvidence()`), from `context.policy` and from `ts` helpers. It has no
// TypeScript file of its own.
package scopemongoose

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// scopePolicy is ScopePolicy of lib/shared/types.ts in the two shapes the dependencies take: the typed members
// perfanalysis reads, and the whole object as the *rule.Policy that secmisc takes.
type scopePolicy struct {
	perfanalysis.ScopePolicy
	policy *rule.Policy
	// cacheKey stands for JSON.stringify(scope) in the program-level hook cache.
	cacheKey string
}

// scopeTable is `Readonly<Record<string, ScopePolicy>>`; only looked up (Object.hasOwn, index), never iterated.
type scopeTable map[string]*scopePolicy

// scopeSettingsOf reads the ScopePolicy members out of the plain policy data of one scope.
type scopeSettingsOf struct {
	Field  string `json:"field"`
	From   string `json:"from"`
	Export string `json:"export"`
}

// scopeTableOf is `context.policy?.<setting>`: nil when the policy has no such setting.
func scopeTableOf(scan *rule.Scan, key *rule.Key[scopeTable], setting string) scopeTable {
	if !scan.Policy.Has(setting) {
		return nil
	}
	return key.InScan(scan, func() scopeTable {
		var entries map[string]json.RawMessage
		if json.Unmarshal(scan.Policy.Data[setting], &entries) != nil {
			return nil
		}
		table := scopeTable{}
		for name, raw := range entries {
			var members map[string]json.RawMessage
			if json.Unmarshal(raw, &members) != nil || members == nil {
				continue
			}
			var settings scopeSettingsOf
			_ = json.Unmarshal(raw, &settings)
			table[name] = &scopePolicy{
				ScopePolicy: perfanalysis.ScopePolicy{Field: settings.Field, From: settings.From, Export: settings.Export},
				policy:      &rule.Policy{Data: members},
				cacheKey:    string(raw),
			}
		}
		return table
	})
}

// hasOwn is Object.hasOwn(scopes, name).
func (table scopeTable) hasOwn(name string) bool {
	_, found := table[name]
	return found
}

// plain is `plain` of scopeEvidence(); it returns nil for undefined.
func plain(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return perfanalysis.ScopeEvidence().Plain(node)
}

// fields is `fields` of scopeEvidence(); nil for undefined.
func fields(expression *ast.Node) *jskit.Map[string, *ast.Node] {
	if expression == nil {
		return nil
	}
	return perfanalysis.ScopeEvidence().Fields(expression)
}

// scalar is `scalar` of scopeEvidence().
func scalar(typ *checker.Type, nullable bool) bool {
	return perfanalysis.ScopeEvidence().Scalar(typ, nullable)
}

// scopedData is `scopedData` of scopeEvidence() with its default `allowPrismaSet = true`.
func scopedData(expression *ast.Node, scope *scopePolicy, typeChecker *checker.Checker, creating bool) bool {
	return perfanalysis.ScopeEvidence().ScopedData(expression, scope.ScopePolicy, typeChecker, creating, true)
}

// trustedValue is `trustedValue` of scopeEvidence().
func trustedValue(expression *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) bool {
	return perfanalysis.ScopeEvidence().TrustedValue(expression, scope.ScopePolicy, typeChecker)
}

// stringValue accepts a nil node.
func stringValue(node *ast.Node) (string, bool) {
	if node == nil {
		return "", false
	}
	return perfanalysis.StringValue(node)
}

// methodName returns "" when there is none: every caller tests it for that
// or compares it with a name.
func methodName(call *ast.Node) string {
	name, _ := secmisc.MethodName(call)
	return name
}

// effectiveProperty is `effectiveProperty(object, key)` without options: the property node, or unknown for the
// string 'unknown'.
func effectiveProperty(object *ast.Node, key string) (property *ast.Node, unknown bool) {
	return coresyntaxast.EffectiveProperty(object, key, nil, 0)
}

// declaredValue is the expression a model declaration holds: a variable's initializer, or what `export default`,
// `module.exports = …`, `exports.name = …` or a property of an exported object hands to the files that import it.
// Nil for every other declaration.
func declaredValue(declaration *ast.Node, typeChecker *checker.Checker) *ast.Node {
	switch {
	case ast.IsVariableDeclaration(declaration):
		return tsx.Unreparse(declaration.Initializer())
	case ast.IsExportAssignment(declaration):
		return expressionOf(declaration)
	case ast.IsBinaryExpression(declaration):
		if declaration.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
			return tsx.Unreparse(declaration.AsBinaryExpression().Right)
		}
	case ast.IsPropertyAssignment(declaration):
		return tsx.Unreparse(declaration.Initializer())
	case ast.IsShorthandPropertyAssignment(declaration):
		if symbol := typeChecker.GetShorthandAssignmentValueSymbol(declaration); symbol != nil && symbol.ValueDeclaration != nil &&
			ast.IsVariableDeclaration(symbol.ValueDeclaration) {
			return tsx.Unreparse(symbol.ValueDeclaration.Initializer())
		}
	}
	return nil
}

// expressionOf is `node.expression` of a call, access or similar node, without synthesized JSDoc casts.
func expressionOf(node *ast.Node) *ast.Node {
	return tsx.Unreparse(node.Expression())
}

// argumentAt is `call.arguments[index]`: nil for undefined.
func argumentAt(args []*ast.Node, index int) *ast.Node {
	if index < 0 || index >= len(args) {
		return nil
	}
	return args[index]
}

// indexOfNode is `nodes.indexOf(node)`.
func indexOfNode(nodes []*ast.Node, node *ast.Node) int {
	for index, candidate := range nodes {
		if candidate == node {
			return index
		}
	}
	return -1
}

// sliceFrom is `items.slice(start)` for a start that may be past the end.
func sliceFrom[Item any](items []Item, start int) []Item {
	if start >= len(items) {
		return nil
	}
	return items[start:]
}

// findLastIndexOf is `items.findLastIndex(test)`.
func findLastIndexOf[Item any](items []Item, test func(item Item) bool) int {
	for index := len(items) - 1; index >= 0; index-- {
		if test(items[index]) {
			return index
		}
	}
	return -1
}

// findIndexOf is `items.findIndex(test)`.
func findIndexOf[Item any](items []Item, test func(item Item) bool) int {
	for index, item := range items {
		if test(item) {
			return index
		}
	}
	return -1
}

// someOf is `items.some(test)`.
func someOf[Item any](items []Item, test func(item Item) bool) bool {
	return findIndexOf(items, test) >= 0
}

// everyOf is `items.every(test)`.
func everyOf[Item any](items []Item, test func(item Item) bool) bool {
	for _, item := range items {
		if !test(item) {
			return false
		}
	}
	return true
}

// hasEffectiveProperty is the truthiness of `effectiveProperty(object, key)`: a property or the string 'unknown'.
func hasEffectiveProperty(object *ast.Node, key string) bool {
	property, unknown := effectiveProperty(object, key)
	return property != nil || unknown
}
