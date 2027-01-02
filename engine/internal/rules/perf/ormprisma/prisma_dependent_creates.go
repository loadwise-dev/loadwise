package ormprisma

import (
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsql"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type inputCreate struct {
	client *ast.Node
	fields map[string]*ast.Node
}

// Proof-only scans can reject ordinary creates before resolving the client.
func startsDependentWrites(awaited *ast.Node) bool {
	result := tsx.Parent(awaited)
	if !ast.IsVariableDeclaration(result) {
		return false
	}
	statement := tsx.Parent(tsx.Parent(result))
	block := tsx.Parent(statement)
	if !ast.IsBlock(block) || !ast.IsArrowFunction(tsx.Parent(block)) {
		return false
	}
	statements := tsx.Statements(block)
	return dependentWriteSteps(statements) && statements[0] == statement
}

func dependentWriteSteps(statements []*ast.Node) bool {
	return len(statements) == 3 || len(statements) == 4 && ast.IsReturnStatement(statements[3])
}

// The input proof establishes cardinality. These checks establish execution and
// the dependency that prevents simply replacing the first create with createMany.
func dependentInputCreates(query prismaLoopQuery, mapping *ast.Node, parent *inputCreate, context *rule.Context) bool {
	callback := query.owner
	if !ast.IsArrowFunction(callback) || !coresyntaxast.IsAsyncFunction(callback) || !ast.IsBlock(callback.Body()) ||
		ast.IsOptionalChain(mapping) || len(tsx.Arguments(mapping)) != 1 || tsx.Arguments(mapping)[0] != callback {
		return false
	}
	join := tsx.Parent(mapping)
	if !ast.IsCallExpression(join) || ast.IsOptionalChain(join) || !ast.IsAwaitExpression(tsx.Parent(join)) ||
		len(tsx.Arguments(join)) != 1 || tsx.Arguments(join)[0] != mapping ||
		!ast.IsPropertyAccessExpression(join.Expression()) || join.Expression().Name().Text() != "all" ||
		!coresyntaxast.IsUnshadowedGlobal(join.Expression().Expression(), "Promise", context.Checker) {
		return false
	}
	// Keep the map in the resolver itself, excluding nested transactions, guards
	// around the join and earlier uses that could trim or replace the array.
	handler := coresyntaxast.EnclosingFunction(join)
	statement := tsx.Parent(tsx.Parent(join))
	if handler == nil || !ast.IsArrowFunction(handler) || !ast.IsExpressionStatement(statement) {
		return false
	}
	block := tsx.Parent(statement)
	if block != handler.Body() {
		wrapper := tsx.Parent(block)
		if !ast.IsTryStatement(wrapper) || wrapper.AsTryStatement().TryBlock != block || tsx.Parent(wrapper) != handler.Body() {
			return false
		}
	}
	statements := tsx.Statements(callback.Body())
	if !dependentWriteSteps(statements) {
		return false
	}
	created := inputWriteDeclaration(statements[0])
	children := inputWriteDeclaration(statements[1])
	inserted := inputWriteDeclaration(statements[2])
	if created == nil || children == nil || inserted == nil || !ast.IsAwaitExpression(created.Initializer()) ||
		created.Initializer().Expression() != query.call || !ast.IsAwaitExpression(inserted.Initializer()) {
		return false
	}
	row := tsx.Parameters(callback)[0].Name()
	source := children.Initializer()
	hasFallback := ast.IsBinaryExpression(source)
	if hasFallback {
		fallback := source.AsBinaryExpression()
		if fallback.OperatorToken.Kind != ast.KindQuestionQuestionToken ||
			!ast.IsArrayLiteralExpression(fallback.Right) || len(fallback.Right.Elements()) != 0 {
			return false
		}
		source = fallback.Left
	}
	if !ast.IsPropertyAccessExpression(source) || ast.IsOptionalChain(source) ||
		!collections.SameBinding(source.Expression(), row, context.Checker) ||
		!requestsql.ZodObjectArray(parent.fields[source.Name().Text()], hasFallback, context) {
		return false
	}
	childClient, childData := inputWriteData(inserted.Initializer().Expression(), "createMany")
	if childClient == nil || !mappedChildren(childData, children.Name(), created.Name(), context) {
		return false
	}
	// Compare local import symbols to exclude injected transaction parameters
	// and unrelated aliases that share a missing target.
	client := context.Checker.GetSymbolAtLocation(parent.client)
	if client == nil || client != context.Checker.GetSymbolAtLocation(childClient) ||
		coresyntaxast.ResolveImportedBinding(parent.client, context.Checker, nil) == nil {
		return false
	}
	childMethod := inserted.Initializer().Expression().Expression().Name()
	_, ok := PrismaModelName(prismaFileSystem(context), childMethod, context.Checker)
	return ok
}

func plainItemParameter(callback *ast.Node) bool {
	params := tsx.Parameters(callback)
	return len(params) == 1 && ast.IsIdentifier(params[0].Name()) &&
		params[0].Initializer() == nil && params[0].AsParameterDeclaration().DotDotDotToken == nil
}

func validatedInputCreate(query prismaLoopQuery, collection *ast.Node, context *rule.Context) *inputCreate {
	client, data := inputWriteData(query.call, "create")
	if client == nil || !plainItemParameter(query.owner) {
		return nil
	}
	fields := requestsql.UnboundedTrpcObjectFields(collection, context)
	if fields == nil || !inputWriteField(data, tsx.Parameters(query.owner)[0].Name(), nil, fields, context) {
		return nil
	}
	return &inputCreate{client: client, fields: fields}
}

func inputWriteDeclaration(statement *ast.Node) *ast.Node {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	declarations := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
	if len(declarations) != 1 || !coresyntaxast.IsConstDeclaration(declarations[0]) ||
		!ast.IsIdentifier(declarations[0].Name()) || declarations[0].Initializer() == nil {
		return nil
	}
	return declarations[0]
}

func inputWriteData(call *ast.Node, operation string) (client, data *ast.Node) {
	if !ast.IsCallExpression(call) || ast.IsOptionalChain(call) || len(tsx.Arguments(call)) != 1 ||
		!hasOnlyOptions(call, "data", "select") {
		return nil, nil
	}
	options := tsx.Unreparse(tsx.Arguments(call)[0])
	if len(options.Properties()) != 1 {
		selection := collections.ReadProperty(options, "select")
		if operation != "create" || len(options.Properties()) != 2 || selection == nil ||
			!ast.IsObjectLiteralExpression(selection) || len(selection.Properties()) != 1 {
			return nil, nil
		}
		if id := collections.ReadProperty(selection, "id"); id == nil || id.Kind != ast.KindTrueKeyword {
			return nil, nil
		}
	}
	access := call.Expression()
	if !ast.IsPropertyAccessExpression(access) || ast.IsOptionalChain(access) || access.Name().Text() != operation ||
		!ast.IsPropertyAccessExpression(access.Expression()) || ast.IsOptionalChain(access.Expression()) ||
		!ast.IsIdentifier(access.Expression().Expression()) {
		return nil, nil
	}
	return access.Expression().Expression(), collections.ReadProperty(options, "data")
}

func mappedChildren(mapping, children, created *ast.Node, context *rule.Context) bool {
	if mapping == nil || !ast.IsCallExpression(mapping) || ast.IsOptionalChain(mapping) ||
		!ast.IsPropertyAccessExpression(mapping.Expression()) || mapping.Expression().Name().Text() != "map" ||
		!collections.SameBinding(mapping.Expression().Expression(), children, context.Checker) || len(tsx.Arguments(mapping)) != 1 {
		return false
	}
	mapper := tsx.Arguments(mapping)[0]
	if !ast.IsArrowFunction(mapper) || coresyntaxast.IsAsyncFunction(mapper) || !plainItemParameter(mapper) {
		return false
	}
	payload := coresyntaxast.SkipParentheses(mapper.Body())
	return inputWriteField(payload, tsx.Parameters(mapper)[0].Name(), created, nil, context)
}

// A spread, dynamic name or duplicate field could replace the dependency.
func inputWriteField(payload, binding, created *ast.Node, fields map[string]*ast.Node, context *rule.Context) bool {
	if payload == nil || !ast.IsObjectLiteralExpression(payload) || !ast.IsIdentifier(binding) {
		return false
	}
	matched, linked := false, created == nil
	keys := make(map[string]bool)
	for _, property := range payload.Properties() {
		if !ast.IsPropertyAssignment(property) {
			return false
		}
		key, known := coresyntaxast.StaticPropertyName(property.Name(), nil)
		// Only the computed form of __proto__ creates an own property here.
		if !known || keys[key] || (key == "__proto__" && !ast.IsComputedPropertyName(property.Name())) {
			return false
		}
		keys[key] = true
		value := property.Initializer()
		if value == nil || !simpleWriteValue(value, binding, fields, context) {
			return false
		}
		if !ast.IsPropertyAccessExpression(value) {
			continue
		}
		if collections.SameBinding(value.Expression(), binding, context.Checker) {
			if fields != nil && fields[value.Name().Text()] == nil {
				return false
			}
			matched = true
		}
		if created != nil && value.Name().Text() == "id" && collections.SameBinding(value.Expression(), created, context.Checker) {
			linked = true
		}
	}
	return matched && linked
}

// Allow direct fields, scalar defaults and simple formatting. Reject arbitrary
// calls, nested waits and writes that can prevent the create from starting.
func writeScalar(value *ast.Node) bool {
	return ast.IsIdentifier(value) || ast.IsLiteralExpression(value) ||
		value.Kind == ast.KindNullKeyword || value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword ||
		ast.IsPropertyAccessExpression(value) && !ast.IsOptionalChain(value) && ast.IsIdentifier(value.Expression())
}

func simpleWriteValue(value, row *ast.Node, fields map[string]*ast.Node, context *rule.Context) bool {
	switch {
	case ast.IsBinaryExpression(value):
		binary := value.AsBinaryExpression()
		return (binary.OperatorToken.Kind == ast.KindBarBarToken || binary.OperatorToken.Kind == ast.KindQuestionQuestionToken) &&
			writeScalar(binary.Left) && writeScalar(binary.Right)
	case ast.IsTemplateExpression(value):
		for _, span := range value.AsTemplateExpression().TemplateSpans.Nodes {
			if !writeScalar(span.Expression()) {
				return false
			}
		}
		return true
	case ast.IsCallExpression(value):
		method := value.Expression()
		if ast.IsOptionalChain(value) || len(tsx.Arguments(value)) != 0 || !ast.IsPropertyAccessExpression(method) ||
			ast.IsOptionalChain(method) || method.Name().Text() != "toLowerCase" && method.Name().Text() != "toUpperCase" {
			return false
		}
		field := method.Expression()
		if fields == nil || !ast.IsPropertyAccessExpression(field) || ast.IsOptionalChain(field) ||
			!collections.SameBinding(field.Expression(), row, context.Checker) {
			return false
		}
		flags := context.Checker.GetTypeAtLocation(field).Flags()
		// An explicit resolver annotation can contradict the actual schema.
		typedString := flags&checker.TypeFlagsStringLike != 0 && context.Program != nil && context.Program.Options != nil && context.StrictNullChecks()
		return (typedString || flags&checker.TypeFlagsAny != 0) && requestsql.ZodStringOutput(fields[field.Name().Text()], context)
	default:
		return writeScalar(value)
	}
}
