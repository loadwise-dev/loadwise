package secmisc

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Scope evidence shared by the object-filter policies (TypeORM, Sequelize, MikroORM, Mongoose, MongoDB and Knex): a filter
// object proves the scope when one of its top-level keys pins the configured field to the trusted helper, because every
// one of those libraries ANDs top-level keys.

// scopePolicyOf reads the `field`, `from` and `export` settings of a ScopePolicy, which the skeleton passes as the
// policy object Node resolved (ScopePolicy is *rule.Policy in the model).
func scopePolicyOf(scope *rule.Policy) perfanalysis.ScopePolicy {
	return perfanalysis.ScopePolicy{Field: scope.String("field"), From: scope.String("from"), Export: scope.String("export")}
}

// plain strips wrappers from an expression and also accepts nil.
func plain(node *ast.Node) *ast.Node {
	if node == nil {
		return nil
	}
	return perfanalysis.ScopeEvidence().Plain(node)
}

func trustedValue(expression *ast.Node, scope *rule.Policy, typeChecker *checker.Checker) bool {
	return perfanalysis.ScopeEvidence().TrustedValue(expression, scopePolicyOf(scope), typeChecker)
}

// FilterSyntax is how a library spells filter operators.
type FilterSyntax struct {
	// FieldKeys name the scoped field, such as `organizationId` or `invoice.organization_id`.
	FieldKeys *jskit.Set[string]
	// And is `$and` (MongoDB, MikroORM) or `[Op.and]` (Sequelize); "" when undefined.
	And string
	// Or is `$or` or `[Op.or]`; "" when undefined.
	Or string
	// Equals is `$eq` or `[Op.eq]`: `{ organizationId: { $eq: requireOrg() } }`; "" when undefined.
	Equals string
	// ComputedKey is the spelling of an accepted computed key, such as `[Op.and]`; any other computed key is opaque. Nil
	// when undefined; ok is false when it returns undefined.
	ComputedKey func(name *ast.Node, typeChecker *checker.Checker) (key string, ok bool)
}

// ObjectEntries are the top-level keys of an object literal. A spread, method or unknown computed key may override the
// scoped field, so the object is opaque (nil). `syntax` is nil when the TS omits it.
func ObjectEntries(expression *ast.Node, typeChecker *checker.Checker, syntax *FilterSyntax) *jskit.Map[string, *ast.Node] {
	node := plain(expression)
	if node == nil || !ast.IsObjectLiteralExpression(node) {
		return nil
	}
	entries := jskit.NewMap[string, *ast.Node]()
	for _, property := range node.Properties() {
		// An empty string is a valid key, so "key is undefined" needs its own flag.
		var key string
		hasKey := false
		var value *ast.Node
		if ast.IsShorthandPropertyAssignment(property) {
			key, hasKey = property.Name().Text(), true
			value = property.Name()
		} else if ast.IsPropertyAssignment(property) {
			name := property.Name()
			value = tsx.Unreparse(property.Initializer())
			if ast.IsIdentifier(name) || ast.IsStringLiteral(name) || ast.IsNoSubstitutionTemplateLiteral(name) {
				key, hasKey = name.Text(), true
			} else if ast.IsComputedPropertyName(name) && syntax != nil && syntax.ComputedKey != nil {
				key, hasKey = syntax.ComputedKey(tsx.Unreparse(name.Expression()), typeChecker)
			}
		}
		if !hasKey || value == nil || key == "__proto__" || entries.Has(key) {
			return nil
		}
		entries.Set(key, value)
	}
	return entries
}

func trustedEquality(value *ast.Node, scope *rule.Policy, typeChecker *checker.Checker, syntax FilterSyntax) bool {
	if trustedValue(value, scope, typeChecker) {
		return true
	}
	var operator *jskit.Map[string, *ast.Node]
	if syntax.Equals != "" {
		operator = ObjectEntries(value, typeChecker, &syntax)
	}
	var equals *ast.Node
	if operator != nil && operator.Len() == 1 {
		equals, _ = operator.Get(syntax.Equals)
	}
	return equals != nil && trustedValue(equals, scope, typeChecker)
}

// ScopedFilter: any verified conjunct narrows every result; every alternative of a disjunction must narrow it.
func ScopedFilter(expression *ast.Node, scope *rule.Policy, typeChecker *checker.Checker, syntax FilterSyntax) bool {
	entries := ObjectEntries(expression, typeChecker, &syntax)
	if entries == nil {
		return false
	}
	for _, key := range syntax.FieldKeys.Values() {
		value, _ := entries.Get(key)
		if value != nil && trustedEquality(value, scope, typeChecker, syntax) {
			return true
		}
	}
	var conjunction *ast.Node
	if syntax.And != "" {
		entry, _ := entries.Get(syntax.And)
		conjunction = plain(entry)
	}
	if conjunction != nil && ast.IsArrayLiteralExpression(conjunction) {
		for _, element := range conjunction.Elements() {
			if ScopedFilter(element, scope, typeChecker, syntax) {
				return true
			}
		}
	}
	var alternatives *ast.Node
	if syntax.Or != "" {
		entry, _ := entries.Get(syntax.Or)
		alternatives = plain(entry)
	}
	if alternatives == nil || !ast.IsArrayLiteralExpression(alternatives) || len(alternatives.Elements()) == 0 {
		return false
	}
	for _, element := range alternatives.Elements() {
		if !ScopedFilter(element, scope, typeChecker, syntax) {
			return false
		}
	}
	return true
}

// PlainSyntax: TypeORM and Knex-style plain keys: the field, or the field qualified by a table or alias. `qualifiers` is
// the TS default `[]`.
func PlainSyntax(field string, qualifiers []string) FilterSyntax {
	fieldKeys := jskit.NewSet(field)
	for _, qualifier := range qualifiers {
		fieldKeys.Add(qualifier + "." + field)
	}
	return FilterSyntax{FieldKeys: fieldKeys}
}

// MongoSyntax: `$and`, `$or` and `$eq`, as MongoDB, Mongoose and MikroORM spell them.
func MongoSyntax(field string) FilterSyntax {
	return FilterSyntax{FieldKeys: jskit.NewSet(field), And: "$and", Or: "$or", Equals: "$eq"}
}

// ScopedDocument: a write document keeps the scope when it does not touch the scoped field, or sets it to the trusted
// helper. `creating` requires the field. Spreads and computed keys are opaque.
func ScopedDocument(expression *ast.Node, scope *rule.Policy, typeChecker *checker.Checker, creating bool) bool {
	entries := ObjectEntries(expression, typeChecker, nil)
	if entries == nil {
		return false
	}
	value, _ := entries.Get(scope.String("field"))
	if value == nil {
		return !creating
	}
	return trustedValue(value, scope, typeChecker)
}

// scopedMongoUpdate: a MongoDB update document: operator objects such as `$set` must keep the scope, and `$rename` may not
// move another field onto it. A pipeline update or a bare replacement field is opaque unless `bareFieldsAreSet`
// (Mongoose casts bare keys into `$set`).
func scopedMongoUpdate(expression *ast.Node, scope *rule.Policy, typeChecker *checker.Checker, bareFieldsAreSet bool) bool {
	entries := ObjectEntries(expression, typeChecker, nil)
	if entries == nil {
		return false
	}
	scopeField := scope.String("field")
	bare := jskit.NewMap[string, *ast.Node]()
	for _, key := range entries.Keys() {
		value, _ := entries.Get(key)
		if !strings.HasPrefix(key, "$") {
			if !bareFieldsAreSet {
				return false
			}
			bare.Set(key, value)
			continue
		}
		fields := ObjectEntries(value, typeChecker, nil)
		if fields == nil {
			return false
		}
		// Every rename target must be a literal other than the scoped field.
		if key == "$rename" && !allOtherTargets(fields.Values(), scopeField) {
			return false
		}
		scoped, _ := fields.Get(scopeField)
		// `$setOnInsert` writes only when an upsert inserts, so a trusted value there keeps the scope.
		assigns := key == "$set" || key == "$setOnInsert"
		if scoped != nil && !(assigns && trustedValue(scoped, scope, typeChecker)) {
			return false
		}
	}
	scoped, _ := bare.Get(scopeField)
	return scoped == nil || trustedValue(scoped, scope, typeChecker)
}

// allOtherTargets reports whether every rename target is a literal other than the scoped field.
func allOtherTargets(targets []*ast.Node, scopeField string) bool {
	for _, target := range targets {
		if text, ok := stringText(target); !ok || text == scopeField {
			return false
		}
	}
	return true
}

func stringText(node *ast.Node) (text string, ok bool) {
	value := plain(node)
	if ast.IsStringLiteral(value) || ast.IsNoSubstitutionTemplateLiteral(value) {
		return value.Text(), true
	}
	return "", false
}

// MethodName is the method a call invokes, `find` in `repo.find()` or `repo['find']()`; ok is false when undefined.
func MethodName(call *ast.Node) (name string, ok bool) {
	access := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(access) {
		return access.Name().Text(), true
	}
	if ast.IsElementAccessExpression(access) {
		if argument := tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression); ast.IsStringLiteralLike(argument) {
			return argument.Text(), true
		}
	}
	return "", false
}

// ReceiverOf: `repo.find(...)` -> `repo`. Nil when undefined.
func ReceiverOf(call *ast.Node) *ast.Node {
	access := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(access) || ast.IsElementAccessExpression(access) {
		return tsx.Unreparse(access.Expression())
	}
	return nil
}

// ChainedCall is one `{ name, call }` entry of ChainedCalls.
type ChainedCall struct {
	Name string
	Call *ast.Node
}

// ChainedCalls are the calls chained after `call`, such as `.populate().lean()` after `Model.find()`. `throughWrappers`
// is the TS default `false`.
func ChainedCalls(call *ast.Node, throughWrappers bool) []ChainedCall {
	var chained []ChainedCall
	current := call
	if throughWrappers {
		current = sharedmisc.OutermostExpression(call)
	}
	for {
		parent := tsx.Parent(current)
		if !(ast.IsPropertyAccessExpression(parent) || (throughWrappers && ast.IsElementAccessExpression(parent))) ||
			tsx.Unreparse(parent.Expression()) != current {
			break
		}
		access := parent
		accessParent := tsx.Parent(access)
		if !ast.IsCallExpression(accessParent) || tsx.Unreparse(accessParent.Expression()) != access {
			break
		}
		name, _ := MethodName(accessParent)
		chained = append(chained, ChainedCall{Name: name, Call: accessParent})
		current = accessParent
		if throughWrappers {
			current = sharedmisc.OutermostExpression(accessParent)
		}
	}
	return chained
}

// ResolvedDeclaration is the symbol a name refers to, through import aliases. Nil when undefined.
func ResolvedDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol != nil && symbol.Flags&ast.SymbolFlagsAlias != 0 {
		symbol = typeChecker.GetAliasedSymbol(symbol)
	}
	if symbol == nil {
		return nil
	}
	if symbol.ValueDeclaration != nil {
		return symbol.ValueDeclaration
	}
	if len(symbol.Declarations) > 0 {
		return symbol.Declarations[0]
	}
	return nil
}

// EntityName is the name of a class passed as an entity target, `Invoice` in `em.find(Invoice, ...)`, or a string entity
// name; ok is false when undefined.
func EntityName(target *ast.Node, typeChecker *checker.Checker) (name string, ok bool) {
	node := plain(target)
	if node == nil {
		return "", false
	}
	if ast.IsStringLiteral(node) {
		return node.Text(), true
	}
	if !ast.IsIdentifier(node) {
		return "", false
	}
	declaration := ResolvedDeclaration(node, typeChecker)
	if declaration != nil && ast.IsClassDeclaration(declaration) && declaration.Name() != nil {
		return declaration.Name().Text(), true
	}
	return "", false
}

// ScopeMessage: `Invoice scope policy: <what is missing>`, the message every object-filter policy reports.
func ScopeMessage(model string, detail string) string {
	return model + " scope policy: " + detail
}
