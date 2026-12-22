// Port of lib/reliability/pool-timeout.ts.

// A `pg` pool or client created without `connectionTimeoutMillis`. node-postgres defaults it to 0, which waits for a
// connection forever, so a saturated pool or an unreachable database hangs every request instead of failing. Libraries
// whose defaults already time out (mysql2 and mysql `connectTimeout`, knex `acquireConnectionTimeout`, mongodb,
// ioredis, mssql, Sequelize, postgres.js) are deliberately left out. The pg pools TypeORM and Drizzle build are checked in
// pool-timeout-wrappers.ts.
package corejsonworking

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	pgPackage    = jsre.MustCompile(`[\\/]node_modules[\\/](?:@types[\\/])?pg(?:-pool)?[\\/]`, "")
	newKeyword   = jsre.MustCompile(`\bnew\b`, "")
	pgClassNames = jskit.NewSet("Pool", "Client")
)

const timeoutOption = pgTimeout

// The constructor is identified by the class it resolves to, so an import alias (`Pool as PgPool`) is still checked
// and an unrelated local class named `Pool` is not.
func pgConstructor(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	resolved := typeChecker.GetResolvedSignature(node)
	if resolved == nil || resolved.Declaration() == nil {
		return nil
	}
	declaration := resolved.Declaration()
	if !pgPackage.Test(ast.GetSourceFileOfNode(declaration).FileName()) {
		return nil
	}
	owner := declaration.Parent
	if ast.IsClassLike(owner) && owner.Name() != nil && pgClassNames.Has(owner.Name().Text()) {
		return declaration
	}
	return nil
}

func supportsTimeout(declaration *ast.Node, typeChecker *checker.Checker, budget float64) bool {
	if !ast.IsConstructorDeclaration(declaration) {
		return false
	}
	parameters := tsx.Parameters(declaration)
	if len(parameters) == 0 {
		return false
	}
	config := parameters[0]
	configType := typeChecker.GetNonNullableType(typeChecker.GetTypeAtLocation(config))
	property := typeChecker.GetPropertyOfType(configType, timeoutOption)
	// Several declarations can describe different budgets in a union or intersection.
	if property == nil || len(property.Declarations) != 1 {
		return false
	}
	propertyDeclaration := property.Declarations[0]
	if !ast.IsPropertySignatureDeclaration(propertyDeclaration) && !ast.IsPropertyDeclaration(propertyDeclaration) {
		return false
	}
	valueType := typeChecker.GetTypeAtLocation(propertyDeclaration.Name())
	members := []*checker.Type{valueType}
	if valueType.IsUnion() {
		members = valueType.Types()
	}
	for _, member := range members {
		if member.Flags()&checker.TypeFlagsNumber != 0 {
			return true
		}
		if member.IsNumberLiteral() {
			if value, isNumber := member.AsLiteralType().Value().(jsnum.Number); isNumber && float64(value) == budget {
				return true
			}
		}
	}
	return false
}

// Whether the configuration visibly lacks the option. The last write decides, and a falsy value such as `0` or
// `undefined` is pg's default, so it does not bound the wait. A configuration held elsewhere (a variable, a spread of
// one, a dynamic key) may set it. A connection string never sets it: pg reads the timer from the
// `connectionTimeoutMillis` property of the argument, so a query parameter in the URL does not enable it.
func lacksTimeout(node *ast.Node, typeChecker *checker.Checker) bool {
	config := astkit.RawArgument(node, 0)
	if config == nil {
		return true
	}
	expression := unwrapped(config)
	if ast.IsStringLiteralLike(expression) {
		return true
	}
	if !ast.IsObjectLiteralExpression(expression) {
		return typeChecker.GetTypeAtLocation(expression).Flags()&checker.TypeFlagsStringLike != 0
	}
	set, known := coresyntaxast.IsEffectivelySet(expression, timeoutOption, typeChecker)
	return known && !set
}

// configuredTimeout is `typeof configuredTimeout === 'number'` when it is a float64, an int or a jsnum.Number.
func numberOf(configuredTimeout any) (float64, bool) {
	switch value := configuredTimeout.(type) {
	case float64:
		return value, true
	case int:
		return float64(value), true
	case jsnum.Number:
		return float64(value), true
	}
	return 0, false
}

// configuredTimeout is the TS `unknown` argument; it is only read for its value, so any carries it.
func CheckPoolTimeout(context *rule.Context, file string, configuredTimeout any) []*rule.Finding {
	sourceFile := context.File
	typeChecker := context.Checker
	if coreresource.IsIgnoredSource(context.FS(), sourceFile, file) {
		return []*rule.Finding{}
	}
	findings := checkWrappedPoolTimeouts(context, file)
	if !newKeyword.Test(sourceFile.Text()) {
		return findings
	}
	budget, hasBudget := numberOf(configuredTimeout)
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		if !ast.IsNewExpression(node) {
			return false
		}
		declaration := pgConstructor(node, typeChecker)
		if declaration == nil || !lacksTimeout(node, typeChecker) {
			return false
		}
		canPreview := hasBudget && supportsTimeout(declaration, typeChecker, budget)
		finding := coreresource.FindingAt(
			sourceFile,
			file,
			node,
			"pool-without-connection-timeout",
			"This pg connection is created without connectionTimeoutMillis, whose default of 0 waits forever. Choose a timeout that fits the caller’s connection acquisition budget.",
		)
		if canPreview {
			finding.Set("configuredTimeout", configuredTimeout)
			finding.Set("fixSelectionKey", timeoutOption+"="+jskit.NumberToString(budget))
		}
		findings = append(findings, finding)
		return false
	}, nil)
	return findings
}
