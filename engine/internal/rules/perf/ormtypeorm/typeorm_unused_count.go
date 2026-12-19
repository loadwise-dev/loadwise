// Port of lib/performance/orm/typeorm-unused-count.ts.
package ormtypeorm

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var typeorm = []string{"typeorm"}

var methods = map[string]struct {
	owners      []string
	replacement string
}{
	"findAndCount":    {[]string{"Repository"}, "find"},
	"findAndCountBy":  {[]string{"Repository"}, "findBy"},
	"getManyAndCount": {[]string{"SelectQueryBuilder"}, "getMany"},
}

// Check is check of typeorm-unused-count.ts. call is a CallExpression.
func Check(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || ast.IsOptionalChain(call) {
		return
	}
	method, known := methods[access.Name().Text()]
	if !known {
		return
	}

	awaited := queryloopsquery.AwaitedResult(call)
	if awaited == nil {
		return
	}
	initializer := sharedmisc.OutermostExpression(awaited)
	binding := tsx.Parent(initializer)
	if !ast.IsVariableDeclaration(binding) || tsx.Unreparse(binding.Initializer()) != initializer || !ast.IsArrayBindingPattern(binding.Name()) {
		return
	}
	elements := binding.Name().Elements()
	if len(elements) == 0 {
		return
	}
	rows := elements[0]
	if !ast.IsBindingElement(rows) || rows.Name() == nil || rows.AsBindingElement().DotDotDotToken != nil {
		return
	}
	for _, element := range elements[1:] {
		if ast.IsBindingElement(element) && element.Name() != nil {
			return
		}
	}
	if !isPackageType(context, access.Expression(), typeorm, method.owners) ||
		!perfanalysis.DeclaredInPackage(context.FS(), access.Name(), context.Checker, typeorm) {
		return
	}

	context.Report(access.Name(), "typeorm-unused-count",
		"`"+access.Name().Text()+"` may run a count query, but this destructuring only keeps the rows. Use `"+method.replacement+"` with the same filter and paging to avoid requesting a total.", "", nil)
}
