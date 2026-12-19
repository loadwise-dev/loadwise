// Port of lib/performance/frontend/angular-teardown.ts.
package frontendlifecycle

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/callsyntax"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// AngularTeardown is the TS interface AngularTeardown.
type AngularTeardown struct {
	Subscriptions  *jskit.Set[string]
	Composites     *jskit.Set[string]
	Notifiers      *jskit.Set[string]
	OwnedNotifiers *jskit.Set[string]
}

// ThisField returns the field name of `this.field` (the TS undefined is ok == false).
func ThisField(expression *ast.Node) (string, bool) {
	if expression != nil &&
		ast.IsPropertyAccessExpression(expression) &&
		expression.Expression().Kind == ast.KindThisKeyword {
		return expression.Name().Text(), true
	}
	return "", false
}

// thisFieldIs is `thisField(expression) === field`; field is never undefined at the call sites.
func thisFieldIs(expression *ast.Node, field string) bool {
	name, ok := ThisField(expression)
	return ok && name == field
}

// SubscriptionField returns the field a subscription call is stored in (the TS undefined is ok == false).
func SubscriptionField(call *ast.Node, teardown *AngularTeardown) (string, bool) {
	parent := tsx.Parent(call)
	if ast.IsCallExpression(parent) &&
		len(parent.Arguments()) > 0 && parent.Arguments()[0] == call &&
		ast.IsPropertyAccessExpression(parent.Expression()) &&
		parent.Expression().Name().Text() == "add" {
		composite, ok := ThisField(parent.Expression().Expression())
		if ok && composite != "" && teardown.Composites.Has(composite) {
			return composite, true
		}
	}
	if ast.IsPropertyDeclaration(parent) && parent.Initializer() == call {
		return perfanalysis.PropertyName(parent)
	}
	if ast.IsBinaryExpression(parent) && parent.AsBinaryExpression().Right == call &&
		parent.AsBinaryExpression().OperatorToken.Kind == ast.KindEqualsToken {
		return ThisField(parent.AsBinaryExpression().Left)
	}
	return "", false
}

func releasedOnPath(statement *ast.Node, field string, method string, continuation bool) bool {
	if ast.IsBlock(statement) {
		statements := statement.Statements()
		next := continuation
		for index := len(statements) - 1; index >= 0; index-- {
			next = releasedOnPath(statements[index], field, method, next)
		}
		return next
	}
	if ast.IsIfStatement(statement) {
		ifStatement := statement.AsIfStatement()
		condition := callsyntax.SkipOuterExpressions(ifStatement.Expression)
		if thisFieldIs(condition, field) {
			return releasedOnPath(ifStatement.ThenStatement, field, method, continuation)
		}
		otherwise := continuation
		if ifStatement.ElseStatement != nil {
			otherwise = releasedOnPath(ifStatement.ElseStatement, field, method, continuation)
		}
		if ast.IsPrefixUnaryExpression(condition) &&
			condition.AsPrefixUnaryExpression().Operator == ast.KindExclamationToken &&
			thisFieldIs(condition.AsPrefixUnaryExpression().Operand, field) {
			return otherwise
		}
		return otherwise && releasedOnPath(ifStatement.ThenStatement, field, method, continuation)
	}
	var expression *ast.Node
	if ast.IsExpressionStatement(statement) || ast.IsReturnStatement(statement) {
		expression = statement.Expression()
	}
	return (expression != nil && releasesField(expression, field, method)) || (continuation && !mayExit(statement))
}

func releasesField(expression *ast.Node, field string, method string) bool {
	value := callsyntax.SkipOuterExpressions(expression)
	if ast.IsBinaryExpression(value) && value.AsBinaryExpression().OperatorToken.Kind == ast.KindAmpersandAmpersandToken {
		binary := value.AsBinaryExpression()
		return thisFieldIs(callsyntax.SkipOuterExpressions(binary.Left), field) && releasesField(binary.Right, field, method)
	}
	if !ast.IsCallExpression(value) || !ast.IsPropertyAccessExpression(value.Expression()) {
		return false
	}
	return value.Expression().Name().Text() == method && thisFieldIs(value.Expression().Expression(), field)
}

func collectReleases(body *ast.Node, teardown *AngularTeardown) {
	candidates := jskit.NewMap[string, *jskit.Set[string]]()
	collections.WalkSkippingFunctions(body, func(node *ast.Node) {
		if !ast.IsCallExpression(node) || !ast.IsPropertyAccessExpression(node.Expression()) {
			return
		}
		method := node.Expression().Name().Text()
		field, ok := ThisField(node.Expression().Expression())
		if !ok || field == "" || (method != "unsubscribe" && method != "next") {
			return
		}
		fields, found := candidates.Get(method)
		if !found {
			fields = jskit.NewSet[string]()
		}
		fields.Add(field)
		candidates.Set(method, fields)
	})
	candidates.Each(func(method string, fields *jskit.Set[string]) {
		released := teardown.Notifiers
		if method == "unsubscribe" {
			released = teardown.Subscriptions
		}
		for _, field := range fields.Values() {
			if releasedOnPath(body, field, method, false) {
				released.Add(field)
			}
		}
	})
}

// AngularTeardownAngularTeardown is the function angularTeardown (the interface keeps the name AngularTeardown).
func AngularTeardownAngularTeardown(classNode *ast.Node, checkerAdapter *checker.Checker) *AngularTeardown {
	teardown := &AngularTeardown{
		Subscriptions:  jskit.NewSet[string](),
		Composites:     jskit.NewSet[string](),
		Notifiers:      jskit.NewSet[string](),
		OwnedNotifiers: jskit.NewSet[string](),
	}
	for _, member := range classNode.Members() {
		if ast.IsMethodDeclaration(member) {
			if name, ok := perfanalysis.PropertyName(member); ok && name == "ngOnDestroy" && member.Body() != nil {
				collectReleases(member.Body(), teardown)
			}
		}
		if !ast.IsPropertyDeclaration(member) || member.Initializer() == nil || !ast.IsNewExpression(member.Initializer()) {
			continue
		}
		field, ok := perfanalysis.PropertyName(member)
		if !ok || field == "" {
			continue
		}
		typeName, _ := collections.ImportedName(member.Initializer().Expression(), checkerAdapter, []string{"rxjs"})
		if typeName == "Subscription" {
			teardown.Composites.Add(field)
		}
		if typeName == "Subject" || typeName == "ReplaySubject" || typeName == "AsyncSubject" {
			teardown.OwnedNotifiers.Add(field)
		}
	}
	return teardown
}
