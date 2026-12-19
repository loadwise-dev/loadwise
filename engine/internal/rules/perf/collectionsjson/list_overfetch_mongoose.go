// Port of lib/performance/collections/list-overfetch-mongoose.ts.
// list-query-overfetch for Mongoose: an awaited `Model.find()` without a projection or `.select()`
// on a schema with Buffer, Mixed, Map or subdocument-array fields.
package collectionsjson

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collectionslist"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const listOverfetchMongooseRuleID = "list-query-overfetch" // RULE_ID of list-overfetch-mongoose.ts

var mongoosePackages = []string{"mongoose"}

// Chain steps that neither project nor bound the rows; any other step (a cursor, setOptions, a
// stored query) keeps the rule quiet.
var neutralChainSteps = map[string]bool{
	"sort": true, "skip": true, "lean": true, "populate": true, "where": true, "session": true, "exec": true,
	"collation": true, "hint": true, "maxTimeMS": true, "read": true, "batchSize": true, "comment": true,
}

var wideTypeNames = map[string]string{
	"Buffer": "Buffer",
	"Mixed":  "Mixed",
	"Object": "Mixed",
	"Map":    "Map",
}

const subdocumentArray = "subdocument array"

type wideField struct {
	name string
	kind string
}

func isNullish(node *ast.Node) bool {
	return node.Kind == ast.KindNullKeyword ||
		(ast.IsIdentifier(node) && node.Text() == "undefined") ||
		ast.IsVoidExpression(node)
}

// `{}` selects every field, so it narrows nothing.
func isEmptyObject(node *ast.Node) bool {
	return ast.IsObjectLiteralExpression(node) && len(node.Properties()) == 0
}

func isMongooseSchema(node *ast.Node, context *rule.Context) bool {
	return node != nil && ast.IsNewExpression(node) &&
		perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(node.Expression()), context.Checker, mongoosePackages)
}

// `[{ title: String }]`, `[commentSchema]` or `[new Schema({...})]`: every document carries a whole list of subdocuments.
func isSubdocumentArray(value *ast.Node, context *rule.Context) bool {
	if !ast.IsArrayLiteralExpression(value) || len(value.Elements()) != 1 {
		return false
	}
	element := sharedmisc.UnwrapExpression(tsx.Unreparse(value.Elements()[0]))
	if ast.IsObjectLiteralExpression(element) {
		return len(element.Properties()) > 0 && perfanalysis.ObjectProperty(element, "type") == nil
	}
	if isMongooseSchema(element, context) {
		return true
	}
	return ast.IsIdentifier(element) && isMongooseSchema(perfanalysis.InitializerOf(element, context.Checker), context)
}

// wideKind is `Buffer`, `Schema.Types.Mixed`, `Object`, `Map`, `{}` or a subdocument array; "" for any other type.
func wideKind(typeNode *ast.Node, context *rule.Context) string {
	if ast.IsObjectLiteralExpression(typeNode) && len(typeNode.Properties()) == 0 {
		return "Mixed"
	}
	if ast.IsIdentifier(typeNode) || ast.IsPropertyAccessExpression(typeNode) {
		var name string
		if ast.IsIdentifier(typeNode) {
			name = typeNode.Text()
		} else {
			name = typeNode.Name().Text()
		}
		return wideTypeNames[name]
	}
	if isSubdocumentArray(typeNode, context) {
		return subdocumentArray
	}
	return ""
}

func wideFields(definition *ast.Node, prefix string, context *rule.Context) []wideField {
	fields := []wideField{}
	for _, property := range definition.Properties() {
		name, ok := perfanalysis.PropertyName(property)
		if !ok || name == "" || !ast.IsPropertyAssignment(property) {
			continue
		}
		value := sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
		path := prefix + name
		typeNode := perfanalysis.ObjectProperty(value, "type")
		// An object without `type` is a nested path whose own fields load with the document.
		if ast.IsObjectLiteralExpression(value) && len(value.Properties()) > 0 && typeNode == nil {
			fields = append(fields, wideFields(value, path+".", context)...)
			continue
		}
		candidate := value
		if typeNode != nil {
			candidate = sharedmisc.UnwrapExpression(typeNode)
		}
		if kind := wideKind(candidate, context); kind != "" {
			fields = append(fields, wideField{name: path, kind: kind})
		}
	}
	return fields
}

// `mongoose.models.Post || mongoose.model('Post', schema)`: the registering branch is the model.
func registeringBranch(initializer *ast.Node) *ast.Node {
	if initializer == nil || !ast.IsBinaryExpression(initializer) {
		return initializer
	}
	binary := initializer.AsBinaryExpression()
	operator := binary.OperatorToken.Kind
	isFallback := operator == ast.KindBarBarToken || operator == ast.KindQuestionQuestionToken
	if isFallback {
		return sharedmisc.UnwrapExpression(tsx.Unreparse(binary.Right))
	}
	return initializer
}

// `AuditLog` -> the definition object of `mongoose.model('AuditLog', new Schema({...}))`; nil when undefined.
func schemaDefinition(receiver *ast.Node, context *rule.Context) *ast.Node {
	value := sharedmisc.UnwrapExpression(receiver)
	if !ast.IsIdentifier(value) && !ast.IsPropertyAccessExpression(value) {
		return nil
	}
	modelCall := registeringBranch(perfanalysis.InitializerOf(value, context.Checker))
	if modelCall == nil || !ast.IsCallExpression(modelCall) {
		return nil
	}
	if name, ok := perfanalysis.CalleeName(modelCall); !ok || name != "model" {
		return nil
	}
	if !perfanalysis.DeclaredInPackage(context.FS(), tsx.Unreparse(modelCall.Expression()), context.Checker, mongoosePackages) {
		return nil
	}
	schema := sharedmisc.UnwrapExpression(argumentAt(modelCall, 1))
	if schema != nil && ast.IsIdentifier(schema) {
		schema = perfanalysis.InitializerOf(schema, context.Checker)
	}
	if !isMongooseSchema(schema, context) {
		return nil
	}
	definition := sharedmisc.UnwrapExpression(argumentAt(schema, 0))
	if definition != nil && ast.IsObjectLiteralExpression(definition) {
		return definition
	}
	return nil
}

// `.limit(0)` means no limit in Mongoose, so only a positive literal up to the page size is small.
func isSmallOrUnknownLimit(step *ast.Node) bool {
	limit := sharedmisc.UnwrapExpression(argumentAt(step, 0))
	if limit == nil || !ast.IsNumericLiteral(limit) {
		return true
	}
	rows, ok := jskit.ToNumber(limit.Text())
	return ok && rows > 0 && rows <= collectionslist.SMALL_PAGE_ROWS
}

// Whether the awaited query chain leaves every field loaded on a page that may be large.
func chainLoadsAllFields(call *ast.Node) bool {
	current := call
	for {
		access := tsx.Parent(current)
		if access == nil || !ast.IsPropertyAccessExpression(access) {
			break
		}
		step := tsx.Parent(access)
		if step == nil || !ast.IsCallExpression(step) {
			break
		}
		name := access.Name().Text()
		if tsx.Unreparse(step.Expression()) != access {
			return false
		}
		if name == "limit" {
			if isSmallOrUnknownLimit(step) {
				return false
			}
		} else if !neutralChainSteps[name] {
			return false
		}
		current = step
	}
	// A query kept in a variable or returned may still be narrowed elsewhere.
	return ast.IsAwaitExpression(tsx.Parent(unwrapParents(current)))
}

func unwrapParents(node *ast.Node) *ast.Node {
	current := node
	for ast.IsParenthesizedExpression(tsx.Parent(current)) {
		current = tsx.Parent(current)
	}
	return current
}

func checkMongoose(call *ast.Node, access *ast.Node, context *rule.Context) {
	if access.Name().Text() != "find" || !perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, mongoosePackages) {
		return
	}
	// A projection or options argument (which may hold one, or a limit) keeps the rule quiet.
	projection := argumentAt(call, 1)
	options := argumentAt(call, 2)
	var projectionValue *ast.Node
	if projection != nil {
		projectionValue = sharedmisc.UnwrapExpression(projection)
	}
	if options != nil || (projectionValue != nil && !isNullish(projectionValue) && !isEmptyObject(projectionValue)) {
		return
	}
	if !chainLoadsAllFields(call) {
		return
	}
	definition := schemaDefinition(tsx.Unreparse(access.Expression()), context)
	if definition == nil {
		return
	}
	wide := wideFields(definition, "", context)
	if len(wide) == 0 {
		return
	}
	labels := make([]string, 0, len(wide))
	for _, field := range wide {
		labels = append(labels, field.name+" ("+field.kind+")")
	}
	context.Report(
		access.Name(),
		listOverfetchMongooseRuleID,
		"find() has no projection and loads large fields for every document ("+strings.Join(labels, ", ")+"). Select only the fields the list needs with `.select()` and load details when one document is opened. Ignore if every field is shown.",
		"",
		nil,
	)
}
