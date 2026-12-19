// Port of lib/performance/orm/unbounded-list-chain.ts.

package orm

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Query steps that keep a Mongoose find() a list of documents; `limit` among them bounds it. Only membership is
// tested, so a map is enough.
var mongooseChainSteps = map[string]bool{
	"sort":       true,
	"select":     true,
	"lean":       true,
	"populate":   true,
	"skip":       true,
	"limit":      true,
	"exec":       true,
	"where":      true,
	"session":    true,
	"collation":  true,
	"hint":       true,
	"maxTimeMS":  true,
	"read":       true,
	"batchSize":  true,
	"setOptions": true,
}

var idListOperators = map[string]bool{"in": true, "$in": true}

// propertyNameOf is propertyName of schema/ts-helpers.ts with "" for undefined, which every caller treats like a
// falsy string.
func propertyNameOf(property *ast.Node) string {
	name, _ := perfanalysis.PropertyName(property)
	return name
}

// isIdListOperator is isIdListOperator of unbounded-list-chain.ts; property is an ObjectLiteralElementLike.
func isIdListOperator(context *rule.Context, property *ast.Node) bool {
	if !ast.IsPropertyAssignment(property) {
		return false
	}
	if name := propertyNameOf(property); name != "" {
		return idListOperators[name]
	}
	nameNode := property.Name()
	return ast.IsComputedPropertyName(nameNode) && strings.HasSuffix(context.NodeText(tsx.Unreparse(nameNode.Expression())), ".in")
}
