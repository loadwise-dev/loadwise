package quality

import (
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const angularInjectionReason = "AngularJS calls this function and fills each parameter in by its name, so no call site can get their order wrong. A long list still means that the function depends on many services."

// angularServices are services that only AngularJS and its usual modules inject, under names no other code gives a
// parameter by chance.
var angularServices = map[string]bool{
	"$scope": true, "$rootScope": true, "$http": true, "$httpProvider": true, "$q": true, "$timeout": true, "$interval": true,
	"$location": true, "$compile": true, "$filter": true, "$injector": true, "$provide": true, "$state": true,
	"$stateParams": true, "$stateProvider": true, "$routeParams": true, "$translate": true, "$uibModal": true,
}

// angularInjectionContext is for a function that AngularJS calls: it asks for one of its services, or it is the last
// entry of a list that names each parameter, as in ['Orders', 'Stock', function (Orders, Stock) {}].
func angularInjectionContext(node *ast.Node) string {
	parameters := tsx.Parameters(node)
	for _, parameter := range parameters {
		if ast.IsIdentifier(parameter.Name()) && angularServices[parameter.Name().Text()] {
			return angularInjectionReason
		}
	}
	list := tsx.Parent(node)
	if list == nil || !ast.IsArrayLiteralExpression(list) || len(list.Elements()) != len(parameters)+1 || list.Elements()[len(parameters)] != node {
		return ""
	}
	for _, name := range list.Elements()[:len(parameters)] {
		if !ast.IsStringLiteral(name) {
			return ""
		}
	}
	return angularInjectionReason
}
