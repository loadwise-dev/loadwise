// Shared glue of the scope policies of this unit: the pieces the TypeScript files each get from module-level
// destructuring (`const { plain, ... } = scopeEvidence()`), from `context.policy` and from `ts` helpers. It has no
// TypeScript file of its own.
package scopedrizzle

import (
	"bytes"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// scopePolicy is ScopePolicy of lib/shared/types.ts in the two shapes the dependencies take: the typed members
// perfanalysis reads, and the whole object as the *rule.Policy that secmisc takes.
type scopePolicy struct {
	perfanalysis.ScopePolicy
	policy *rule.Policy
	// tableFrom is the string `tableFrom` member of the drizzle scopes; tableFromIsString is false when it is absent
	// or not a string, so `scopes[table].tableFrom === binding.from` can never hold.
	tableFrom         string
	tableFromIsString bool
}

// scopeTable is `Readonly<Record<string, ScopePolicy>>`. names keeps Object.keys order for the policies that iterate it.
type scopeTable struct {
	entries map[string]*scopePolicy
	names   []string
}

// scopeSettingsOf reads the ScopePolicy members out of the plain policy data of one scope.
type scopeSettingsOf struct {
	Field     string          `json:"field"`
	From      string          `json:"from"`
	Export    string          `json:"export"`
	TableFrom json.RawMessage `json:"tableFrom"`
}

// scopeTableOf is `context.policy?.<setting>`: nil when the policy has no such setting.
func scopeTableOf(scan *rule.Scan, key *rule.Key[*scopeTable], setting string) *scopeTable {
	if !scan.Policy.Has(setting) {
		return nil
	}
	return key.InScan(scan, func() *scopeTable {
		return readScopeTable(scan.Policy.Data[setting])
	})
}

func readScopeTable(raw json.RawMessage) *scopeTable {
	members, names, ok := orderedObjectMembers(raw)
	if !ok {
		return nil
	}
	table := &scopeTable{entries: map[string]*scopePolicy{}}
	for _, name := range names {
		memberRaw := members[name]
		var memberData map[string]json.RawMessage
		if json.Unmarshal(memberRaw, &memberData) != nil || memberData == nil {
			continue
		}
		var settings scopeSettingsOf
		_ = json.Unmarshal(memberRaw, &settings)
		policy := &scopePolicy{
			ScopePolicy: perfanalysis.ScopePolicy{Field: settings.Field, From: settings.From, Export: settings.Export},
			policy:      &rule.Policy{Data: memberData},
		}
		if json.Unmarshal(settings.TableFrom, &policy.tableFrom) == nil && len(settings.TableFrom) > 0 && settings.TableFrom[0] == '"' {
			policy.tableFromIsString = true
		}
		table.entries[name] = policy
		table.names = append(table.names, name)
	}
	return table
}

// orderedObjectMembers reads a JSON object into its members and the key order `Object.keys` gives after JSON.parse:
// integer-like keys first in ascending order, then the others in insertion order. A repeated key keeps its first
// position and its last value.
func orderedObjectMembers(raw json.RawMessage) (members map[string]json.RawMessage, names []string, ok bool) {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	opening, err := decoder.Token()
	if delimiter, isDelimiter := opening.(json.Delim); err != nil || !isDelimiter || delimiter != '{' {
		return nil, nil, false
	}
	members = map[string]json.RawMessage{}
	for decoder.More() {
		keyToken, err := decoder.Token()
		key, isKey := keyToken.(string)
		if err != nil || !isKey {
			return nil, nil, false
		}
		var value json.RawMessage
		if decoder.Decode(&value) != nil {
			return nil, nil, false
		}
		if _, repeated := members[key]; !repeated {
			names = append(names, key)
		}
		members[key] = value
	}
	var integerKeys []string
	var otherKeys []string
	for _, name := range names {
		if _, isIndex := arrayIndexOf(name); isIndex {
			integerKeys = append(integerKeys, name)
		} else {
			otherKeys = append(otherKeys, name)
		}
	}
	slices.SortFunc(integerKeys, func(left string, right string) int {
		leftIndex, _ := arrayIndexOf(left)
		rightIndex, _ := arrayIndexOf(right)
		switch {
		case leftIndex < rightIndex:
			return -1
		case leftIndex > rightIndex:
			return 1
		}
		return 0
	})
	return members, append(integerKeys, otherKeys...), true
}

// arrayIndexOf reports whether the key is a canonical array index (an integer below 2^32 - 1 without a leading zero).
func arrayIndexOf(key string) (uint64, bool) {
	const maxArrayIndex = 1<<32 - 2
	index, err := strconv.ParseUint(key, 10, 64)
	if err != nil || index > maxArrayIndex || strconv.FormatUint(index, 10) != key {
		return 0, false
	}
	return index, true
}

// hasOwn is Object.hasOwn(scopes, name).
func (table *scopeTable) hasOwn(name string) bool {
	_, found := table.entries[name]
	return found
}

// get is `scopes[name]`.
func (table *scopeTable) get(name string) *scopePolicy {
	return table.entries[name]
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

// scopedData is `scopedData` of scopeEvidence().
func scopedData(expression *ast.Node, scope *scopePolicy, typeChecker *checker.Checker, creating bool, allowPrismaSet bool) bool {
	return perfanalysis.ScopeEvidence().ScopedData(expression, scope.ScopePolicy, typeChecker, creating, allowPrismaSet)
}

// scopeFixEvidence is `scopeFixEvidence` of scopeEvidence(): the `{ verifiedScopeField }` details, nil for undefined.
func scopeFixEvidence(site *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) *rule.Object {
	verifiedScopeField, found := perfanalysis.ScopeEvidence().ScopeFixEvidence(site, scope.ScopePolicy, typeChecker)
	if !found {
		return nil
	}
	return rule.NewObject().Set("verifiedScopeField", verifiedScopeField)
}

// trustedValue is `trustedValue` of scopeEvidence().
func trustedValue(expression *ast.Node, scope *scopePolicy, typeChecker *checker.Checker) bool {
	return perfanalysis.ScopeEvidence().TrustedValue(expression, scope.ScopePolicy, typeChecker)
}

// stringValue is `stringValue` of ts-helpers.ts, which takes undefined; "" with false is undefined.
func stringValue(node *ast.Node) (string, bool) {
	if node == nil {
		return "", false
	}
	return perfanalysis.StringValue(node)
}

// methodName is `methodName` of object-filter.ts, with "" for undefined: every caller tests it for truthiness.
func methodName(call *ast.Node) string {
	name, _ := secmisc.MethodName(call)
	return name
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

// sliceFrom is `items.slice(start)` for a start that may be past the end.
func sliceFrom[Item any](items []Item, start int) []Item {
	if start >= len(items) {
		return nil
	}
	return items[start:]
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

// setOf builds a `new Set([...])` that is only tested for membership.
func setOf(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

// callExpressionChecks is `{ CallExpression: [check] }`.
func callExpressionChecks(check model.SecurityCheck) *jskit.Map[string, []model.SecurityCheck] {
	checks := jskit.NewMap[string, []model.SecurityCheck]()
	checks.Set("CallExpression", []model.SecurityCheck{check})
	return checks
}
