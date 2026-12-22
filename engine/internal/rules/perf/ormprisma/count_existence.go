package ormprisma

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverssql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const mongodbPackage = "mongodb"

func zeroComparisons(operator ast.Kind) bool {
	switch operator {
	case ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsEqualsToken,
		ast.KindEqualsEqualsToken, ast.KindExclamationEqualsToken:
		return true
	}
	return false
}

func existenceThresholds(operator ast.Kind, countOnLeft bool) (float64, bool) {
	switch operator {
	case ast.KindGreaterThanToken, ast.KindLessThanEqualsToken:
		if countOnLeft {
			return 0, true
		}
		return 1, true
	case ast.KindGreaterThanEqualsToken, ast.KindLessThanToken:
		if countOnLeft {
			return 1, true
		}
		return 0, true
	}
	return 0, false
}

type comparisonResult string

const (
	present comparisonResult = "present"
	absent  comparisonResult = "absent"
)

// (await count) > 0, === 0, >= 1 and their mirrored forms: the comparison only tells whether
// any row matched.
func countComparison(awaited *ast.Node) comparisonResult {
	count := sharedmisc.OutermostExpression(awaited)
	parent := tsx.Parent(count)
	if !ast.IsBinaryExpression(parent) {
		return ""
	}
	comparison := parent.AsBinaryExpression()
	countOnLeft := tsx.Unreparse(comparison.Left) == count
	threshold := comparison.Left
	if countOnLeft {
		threshold = comparison.Right
	}
	threshold = tsx.Unreparse(threshold)
	for ast.IsParenthesizedExpression(threshold) {
		threshold = tsx.Unreparse(threshold.Expression())
	}
	if !ast.IsNumericLiteral(threshold) {
		return ""
	}
	operator := comparison.OperatorToken.Kind
	expected, known := existenceThresholds(operator, countOnLeft)
	zeroComparison := zeroComparisons(operator)
	if zeroComparison {
		expected, known = 0, true
	}
	if value, ok := jskit.ToNumber(threshold.Text()); !known || !ok || value != expected {
		return ""
	}
	if zeroComparison {
		if operator == ast.KindEqualsEqualsToken || operator == ast.KindEqualsEqualsEqualsToken {
			return absent
		}
		return present
	}
	greaterOperator := operator == ast.KindGreaterThanToken || operator == ast.KindGreaterThanEqualsToken
	if countOnLeft == greaterOperator {
		return present
	}
	return absent
}

func comparesCountWithNone(awaited *ast.Node) bool {
	return countComparison(awaited) != ""
}

func receiverHas(access *ast.Node, member string, context *rule.Context) bool {
	receiver := context.Checker.GetTypeAtLocation(tsx.Unreparse(access.Expression()))
	return context.Checker.GetPropertyOfType(receiver, member) != nil
}

func mikroCountFilter(where *ast.Node, typeChecker *checker.Checker) string {
	if where == nil {
		return ""
	}
	filterType := typeChecker.GetTypeAtLocation(where)
	if filterType.Flags()&checker.TypeFlagsUndefined != 0 {
		return ""
	}
	if filterType.IsUnion() {
		for _, member := range filterType.Types() {
			if member.Flags()&checker.TypeFlagsUndefined != 0 {
				return "where ?? {}"
			}
		}
	}
	return "where"
}

// appendSpreadTuple appends the elements of a spread array literal that keeps the arguments within the limit.
func appendSpreadTuple(resolved []*ast.Node, spread *ast.Node, maximumArguments int) ([]*ast.Node, bool) {
	tuple := ast.SkipOuterExpressions(spread.Expression(), ast.OEKAll)
	if !ast.IsArrayLiteralExpression(tuple) || len(resolved)+len(tuple.Elements()) > maximumArguments {
		return nil, false
	}
	for _, element := range tuple.Elements() {
		element = tsx.Unreparse(element)
		if ast.IsSpreadElement(element) || ast.IsOmittedExpression(element) {
			return nil, false
		}
		resolved = append(resolved, element)
	}
	return resolved, true
}

func mikroManagerCountArguments(args []*ast.Node) []*ast.Node {
	// The third position may change which rows the count checks through options such as schema and filters.
	const maximumArguments = 2
	var resolved []*ast.Node
	for _, argument := range args {
		argument = tsx.Unreparse(argument)
		if !ast.IsSpreadElement(argument) {
			resolved = append(resolved, argument)
		} else {
			var ok bool
			if resolved, ok = appendSpreadTuple(resolved, argument, maximumArguments); !ok {
				return nil
			}
		}
		if len(resolved) > maximumArguments {
			return nil
		}
	}
	return resolved
}

func mikroCountAdvice(call, access *ast.Node, context *rule.Context) string {
	typeChecker := context.Checker
	args := tsx.Arguments(call)
	receiver, declared := ormresolverssql.DeclaringType(access.Name(), typeChecker)
	if !declared {
		if inferred := relcore.DeclaredMikroOrmReceiverName(tsx.Unreparse(access.Expression()), typeChecker, nil); inferred != nil {
			receiver = *inferred
		}
	}
	if strings.HasSuffix(receiver, "EntityManager") {
		resolved := mikroManagerCountArguments(args)
		if resolved == nil {
			return ""
		}
		var where *ast.Node
		if len(resolved) > 1 {
			where = resolved[1]
		}
		filter := mikroCountFilter(where, typeChecker)
		if filter == "" {
			return "Use `em.findAll(Entity, { limit: 1, fields: [primaryKey] })` with the same entity, then test for an empty result."
		}
		return "Use `em.find(Entity, " + filter + ", { limit: 1, fields: [primaryKey] })` with the same entity and use the count's filter as `where`, then test for an empty result."
	}
	if len(args) > 1 || len(args) == 1 && ast.IsSpreadElement(tsx.Unreparse(args[0])) {
		return ""
	}
	return "Use `find()` with the same filter, `limit: 1` and `fields` set to the primary key, then test for an empty result; it stops at the first match."
}

type packageTypeCheck = func(*ast.Node, []string, []string) bool

var countPackageType = rule.NewKey[packageTypeCheck]("R-perf-orm-prisma.countPackageType")

// The advice for a count whose call shape keeps the same filter in the existence read, or undefined.
func existenceAdvice(call, access *ast.Node, context *rule.Context) string {
	name := access.Name().Text()
	typeChecker := context.Checker
	receiver := tsx.Unreparse(access.Expression())
	owner := relcore.MethodOwner(access.Name(), typeChecker)
	if owner == nil && typeChecker.GetSymbolAtLocation(access.Name()) == nil {
		owner = relcore.DeclaredTypeormOwner(receiver, typeChecker)
		if owner == nil {
			owner = relcore.DeclaredMikroOrmOwner(receiver, typeChecker, nil)
		}
	}
	args := tsx.Arguments(call)
	if owner != nil {
		switch *owner {
		case "TypeORM":
			exists, noun := "exists", "options"
			sameOptions := len(args) == 1
			if name == "countBy" {
				exists, noun = "existsBy", "filter"
			} else {
				sameOptions = ormresolverssql.OnlyOptionKeys(args, []string{"where"})
			}
			if !sameOptions || !receiverHas(access, exists, context) {
				return ""
			}
			return "Use `Repository." + exists + "()` with the same " + noun + "; it stops at the first match."
		case "Sequelize":
			if name == "count" && ormresolverssql.OnlyOptionKeys(args, []string{"where"}) {
				return "Use `findOne({ where, attributes: [primaryKey] })` and test the result for null; it stops at the first match."
			}
		case "Mongoose Model":
			if name == "countDocuments" && len(args) <= 1 {
				return "Use `Model.exists(filter)`, which stops at the first match and resolves to null when nothing matches."
			}
		case "MikroORM":
			if name == "count" {
				return mikroCountAdvice(call, access, context)
			}
		}
	}
	if name == "countDocuments" && len(args) <= 1 {
		isPackageType := countPackageType.InFile(context, func() packageTypeCheck {
			return perfanalysis.CreatePackageTypeChecker(context.FS(), typeChecker)
		})
		if isPackageType(receiver, []string{mongodbPackage}, []string{"Collection"}) {
			return "Pass `{ limit: 1 }` as the count options, or use `findOne(filter, { projection: { _id: 1 } })`; either stops at the first match."
		}
	}
	return ""
}

func CheckCountForExistence(call *ast.Node, context *rule.Context) {
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) || ast.IsOptionalChain(call) {
		return
	}
	switch access.Name().Text() {
	case "count", "countBy", "countDocuments":
	default:
		return
	}
	awaited := queryloopsquery.AwaitedResult(call)
	if awaited == nil {
		return
	}
	comparison := countComparison(awaited)
	if comparison == "" {
		return
	}
	advice := existenceAdvice(call, access, context)
	if advice == "" {
		return
	}
	condition := "no match exists"
	if comparison == present {
		condition = "a match exists"
	}
	context.Report(access.Name(), "orm-count-for-existence",
		"This "+access.Name().Text()+"() comparison only checks whether any row exists, but the database counts every match. "+advice+" Keep the condition true when "+condition+".", "", nil)
}
