package frontendfrontend2

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Require a URL input from this render. A dependency that changes only the
// effect's other work is not evidence that the response can become stale.
func changingFetchURL(fetch, effect *ast.Node, checker *checker.Checker) bool {
	url := astkit.RawArgument(fetch, 0)
	deps := astkit.RawArgument(effect, 1)
	if url == nil || deps == nil || !ast.IsArrayLiteralExpression(deps) {
		return false
	}
	if options := astkit.RawArgument(fetch, 1); options != nil {
		method, known := fetchOption(options, "method", checker)
		if !known || method != nil && (!ast.IsStringLiteralLike(method) || !strings.EqualFold(method.Text(), "GET")) {
			return false
		}
	}
	fromDependency := func(input *ast.Node) bool {
		if !ast.IsIdentifier(input) || isStableDependency(input, checker) {
			return false
		}
		binding := astkit.ValueDeclaration(input, checker)
		if binding == nil {
			return false
		}
		if ast.IsBindingElement(binding) && ast.IsObjectBindingPattern(binding.Parent) {
			binding = binding.Parent.Parent
			if ast.IsVariableDeclaration(binding) && binding.Initializer() != nil && ast.IsIdentifier(binding.Initializer()) {
				binding = astkit.ValueDeclaration(binding.Initializer(), checker)
			}
		}
		if binding == nil || !ast.IsParameterDeclaration(binding) || binding.Parent != tsx.FindAncestor(effect, ast.IsFunctionLike) {
			return false
		}
		for _, dep := range deps.Elements() {
			if ast.IsIdentifier(dep) && checker.GetSymbolAtLocation(dep) == checker.GetSymbolAtLocation(input) {
				return true
			}
		}
		return false
	}
	if ast.IsTemplateExpression(url) {
		for _, span := range url.AsTemplateExpression().TemplateSpans.Nodes {
			if fromDependency(span.AsTemplateSpan().Expression) {
				return true
			}
		}
		return false
	}
	return fromDependency(url) && varyingStringURL(checker.GetTypeAtLocation(url))
}

// A Request passed in by a parent can already carry a signal or a write
// method. A single literal string cannot change between renders.
func varyingStringURL(input *checker.Type) bool {
	if !input.IsUnion() {
		return input.Flags()&checker.TypeFlagsStringLike != 0 && input.Flags()&checker.TypeFlagsStringLiteral == 0
	}
	for _, choice := range input.Types() {
		if choice.Flags()&checker.TypeFlagsStringLike == 0 {
			return false
		}
	}
	return len(input.Types()) > 1
}

func fetchConst(statement *ast.Node) *ast.Node {
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	list := statement.AsVariableStatement().DeclarationList
	items := list.AsVariableDeclarationList().Declarations.Nodes
	if list.Flags&ast.NodeFlagsConst == 0 || len(items) != 1 || items[0].Initializer() == nil {
		return nil
	}
	return items[0]
}

// A directly invoked local async function is the effect's entire work.
// Additional statements can register cleanup, invalidate a request or gate it.
func staleFetchResult(fetch, effect *ast.Node, checker *checker.Checker) bool {
	callback := skipOuterExpressions(astkit.RawArgument(effect, 0))
	body := tsx.Statements(callback.Body())
	if len(body) != 2 || !ast.IsExpressionStatement(body[1]) {
		return false
	}
	loader := fetchConst(body[0])
	if loader == nil || !ast.IsIdentifier(loader.Name()) || !ast.IsArrowFunction(loader.Initializer()) {
		return false
	}
	fn := loader.Initializer()
	if !coresyntaxast.IsAsyncFunction(fn) || len(tsx.Parameters(fn)) != 0 || !ast.IsBlock(fn.Body()) {
		return false
	}
	run := body[1].Expression()
	if ast.IsVoidExpression(run) {
		run = run.Expression()
	}
	if !ast.IsCallExpression(run) || !ast.IsIdentifier(run.Expression()) || len(tsx.Arguments(run)) != 0 ||
		astkit.ValueDeclaration(run.Expression(), checker) != loader || !changingFetchURL(fetch, effect, checker) {
		return false
	}
	steps := tsx.Statements(fn.Body())
	if len(steps) == 1 && ast.IsTryStatement(steps[0]) && steps[0].AsTryStatement().FinallyBlock == nil {
		steps = tsx.Statements(steps[0].AsTryStatement().TryBlock)
	}
	if len(steps) != 3 && len(steps) != 4 {
		return false
	}
	response, result := fetchConst(steps[0]), fetchConst(steps[1])
	if response == nil || !ast.IsIdentifier(response.Name()) || !ast.IsAwaitExpression(response.Initializer()) ||
		response.Initializer().Expression() != fetch || result == nil || !ast.IsAwaitExpression(result.Initializer()) {
		return false
	}
	read := result.Initializer().Expression()
	if !ast.IsCallExpression(read) || !ast.IsPropertyAccessExpression(read.Expression()) || read.Expression().Name().Text() != "json" ||
		!ast.IsIdentifier(read.Expression().Expression()) || astkit.ValueDeclaration(read.Expression().Expression(), checker) != response {
		return false
	}
	if len(steps) == 4 {
		field := fetchConst(steps[2])
		if field == nil || !ast.IsIdentifier(field.Initializer()) || astkit.ValueDeclaration(field.Initializer(), checker) != result ||
			!ast.IsObjectBindingPattern(field.Name()) || len(field.Name().Elements()) != 1 {
			return false
		}
		result = field.Name().Elements()[0]
	}
	return writesFetchResult(steps[len(steps)-1], result, checker)
}

func writesFetchResult(statement, result *ast.Node, checker *checker.Checker) bool {
	isResult := func(value *ast.Node) bool {
		return ast.IsIdentifier(value) && astkit.ValueDeclaration(value, checker) == result
	}
	if ast.IsIfStatement(statement) && isResult(statement.Expression()) {
		statement = statement.AsIfStatement().ThenStatement
		if ast.IsBlock(statement) && len(tsx.Statements(statement)) == 1 {
			statement = tsx.Statements(statement)[0]
		}
	}
	if !ast.IsExpressionStatement(statement) {
		return false
	}
	write := statement.Expression()
	if !ast.IsCallExpression(write) || !ast.IsIdentifier(write.Expression()) ||
		len(tsx.Arguments(write)) != 1 || !isResult(tsx.Arguments(write)[0]) {
		return false
	}
	setter := astkit.ValueDeclaration(write.Expression(), checker)
	if setter == nil || !ast.IsBindingElement(setter) || !ast.IsArrayBindingPattern(setter.Parent) ||
		len(setter.Parent.Elements()) != 2 || setter.Parent.Elements()[1] != setter || setter.Initializer() != nil ||
		setter.AsBindingElement().DotDotDotToken != nil {
		return false
	}
	state := setter.Parent.Parent
	if !ast.IsVariableDeclaration(state) || state.Parent.Flags&ast.NodeFlagsConst == 0 ||
		state.Initializer() == nil || !ast.IsCallExpression(state.Initializer()) {
		return false
	}
	hook, ok := collections.ImportedName(state.Initializer().Expression(), checker, collections.REACT_MODULES)
	return ok && hook == "useState"
}
