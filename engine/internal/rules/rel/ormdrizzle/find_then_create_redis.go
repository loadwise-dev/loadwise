package ormdrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var redisPackages = append(append([]string{}, requestnode.IOREDIS_PACKAGES...), requestnode.NODE_REDIS_PACKAGES...)
var redisLookups = map[string]bool{"get": true, "exists": true}
var redisWrites = map[string]bool{"set": true}

const keyField = "key"
const onlyIfMissing = "NX"

// redisAccess is the property access of a call to one of the methods on a Redis client; nil where TypeScript returns
// undefined.
func redisAccess(call *ast.Node, methods map[string]bool, context *rule.Context) *ast.Node {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || !methods[access.Name().Text()] {
		return nil
	}
	if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, redisPackages) {
		return access
	}
	return nil
}

// isMarker: a fixed marker such as `'1'` or `'locked'` is a claim; a computed value is usually a cache fill, where a
// second writer is harmless.
func isMarker(value *ast.Node) bool {
	expression := skipOuterExpressions(value)
	if expression == nil {
		return false
	}
	return ast.IsStringLiteral(expression) ||
		ast.IsNoSubstitutionTemplateLiteral(expression) ||
		ast.IsNumericLiteral(expression) ||
		expression.Kind == ast.KindTrueKeyword ||
		expression.Kind == ast.KindFalseKeyword
}

// writesOnlyIfMissing: ioredis `'NX'` and node-redis `{ NX: true }` or `{ condition: 'NX' }` already make the write
// conditional; `{ NX: false }` does not.
func writesOnlyIfMissing(options []*ast.Node) bool {
	for _, option := range options {
		expression := skipOuterExpressions(option)
		if ast.IsStringLiteral(expression) {
			if jskit.ToUpperCase(expression.Text()) == onlyIfMissing {
				return true
			}
			continue
		}
		if !ast.IsObjectLiteralExpression(expression) {
			continue
		}
		if objectWritesOnlyIfMissing(expression) {
			return true
		}
	}
	return false
}

// objectWritesOnlyIfMissing is writesOnlyIfMissing for one options object.
func objectWritesOnlyIfMissing(object *ast.Node) bool {
	for _, property := range object.Properties() {
		if !ast.IsPropertyAssignment(property) {
			continue
		}
		value := skipOuterExpressions(property.Initializer())
		name, _ := perfanalysis.PropertyName(property)
		if name == onlyIfMissing {
			if value.Kind != ast.KindFalseKeyword {
				return true
			}
			continue
		}
		if text, ok := perfanalysis.StringValue(value); name == "condition" && ok && text == onlyIfMissing {
			return true
		}
	}
	return false
}

// redisLookupOf is a Redis `get(key)` or `exists(key)` on an ioredis or node-redis client; nil where TypeScript
// returns undefined.
func redisLookupOf(call *ast.Node, context *rule.Context) *lookupSite {
	access := redisAccess(call, redisLookups, context)
	arguments := tsx.Arguments(call)
	if access == nil || len(arguments) != 1 {
		return nil
	}
	fields := jskit.NewMap[string, string]()
	fields.Set(keyField, normalized(arguments[0]))
	return &lookupSite{
		library: libraryRedis,
		model:   "redis",
		table:   nil,
		call:    call,
		method:  access.Name().Text(),
		fields:  fields,
	}
}

// redisCreationOf is a Redis `set(key, marker)` without `NX`; nil where TypeScript returns undefined.
func redisCreationOf(call *ast.Node, context *rule.Context) *creationSite {
	access := redisAccess(call, redisWrites, context)
	arguments := tsx.Arguments(call)
	var key, value *ast.Node
	var options []*ast.Node
	if len(arguments) > 0 {
		key = arguments[0]
	}
	if len(arguments) > 1 {
		value = arguments[1]
	}
	if len(arguments) > 2 {
		options = arguments[2:]
	}
	if access == nil || key == nil || !isMarker(value) || writesOnlyIfMissing(options) {
		return nil
	}
	fields := jskit.NewMap[string, string]()
	fields.Set(keyField, normalized(key))
	return &creationSite{
		library: libraryRedis,
		model:   "redis",
		table:   nil,
		node:    access.Name(),
		method:  "set",
		fields:  fields,
	}
}
