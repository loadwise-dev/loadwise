// Port of lib/performance/analysis/collection-orm-lists.ts.
// Recognises a query call (or a builder chain ending in one) that returns a list of rows, and the limit
// it was given: a small literal bounds the list, a page size leaves it unknown, no limit makes it large.
package ormprisma

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestsequelize"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverssql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Where a list method takes its row limit: the options argument and the option names it reads there.
type limitOptions struct {
	argument int
	names    []string
}

type ormListCallInfo struct {
	label string
	// Undefined when the method takes no limit option, such as TypeORM findBy(where) or getMany().
	limitOptions *limitOptions
	// Libraries Loadwise only recognises by row source; their limit can sit in any argument.
	anyArgument bool
}

const maxOptionAliasHops = 3
const unknownTypeFlags = checker.TypeFlagsAny | checker.TypeFlagsUnknown

func optionsIn(names ...string) *limitOptions { return &limitOptions{argument: 0, names: names} }

// The initializer of a local const that expression names, so const options = { take: 5 } is read through.
func constInitializer(expression *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if !ast.IsIdentifier(expression) {
		return nil
	}
	symbol := typeChecker.GetSymbolAtLocation(expression)
	if symbol == nil {
		return nil
	}
	declaration := symbol.ValueDeclaration
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || declaration.Initializer() == nil {
		return nil
	}
	if tsx.Parent(declaration).Flags&ast.NodeFlagsConst == 0 {
		return nil
	}
	return tsx.Unreparse(declaration.Initializer())
}

// Whether a value Loadwise cannot read may still carry one of the limit options, judged by its type.
func mayCarryLimit(expression *ast.Node, names []string, typeChecker *checker.Checker) bool {
	valueType := typeChecker.GetTypeAtLocation(expression)
	if valueType.Flags()&unknownTypeFlags != 0 || valueType.IsUnion() {
		return true
	}
	for _, name := range names {
		if typeChecker.GetPropertyOfType(valueType, name) != nil {
			return true
		}
	}
	return false
}

func limitValue(name string, value *ast.Node, typeChecker *checker.Checker, hops int) collectionanalysis.Traced {
	if hops < maxOptionAliasHops {
		if resolved := constInitializer(ast.SkipOuterExpressions(value, ast.OEKAll), typeChecker); resolved != nil {
			return limitValue(name, resolved, typeChecker, hops+1)
		}
	}
	size, ok := collectionanalysis.SmallLiteralValue(value)
	if !ok {
		return unknownTrace(name + ": page size")
	}
	return collectionanalysis.Bounded(name+": small literal", size, 0)
}

func unreadableLimit() *collectionanalysis.Traced {
	limit := unknownTrace("options may set a limit")
	return &limit
}

// The limit an options value ends up with under JavaScript property order: a later property or spread
// overrides an earlier one. Undefined when no limit is set; unknown when a spread or value may set one.
func effectiveLimit(options *ast.Node, names []string, typeChecker *checker.Checker, hops int) *collectionanalysis.Traced {
	value := ast.SkipOuterExpressions(options, ast.OEKAll)
	if hops < maxOptionAliasHops {
		if aliased := constInitializer(value, typeChecker); aliased != nil {
			return effectiveLimit(aliased, names, typeChecker, hops+1)
		}
	}
	if !ast.IsObjectLiteralExpression(value) {
		if mayCarryLimit(value, names, typeChecker) {
			return unreadableLimit()
		}
		return nil
	}
	var limit *collectionanalysis.Traced
	for _, property := range value.Properties() {
		if ast.IsSpreadAssignment(property) {
			if spread := effectiveLimit(tsx.Unreparse(property.Expression()), names, typeChecker, hops+1); spread != nil {
				limit = spread
			}
			continue
		}
		key := property.Name()
		if key == nil || !ast.IsIdentifier(key) || key.Text() == "" || !slices.Contains(names, key.Text()) {
			continue
		}
		switch property.Kind {
		case ast.KindPropertyAssignment:
			resolved := limitValue(key.Text(), tsx.Unreparse(property.Initializer()), typeChecker, 0)
			limit = &resolved
		case ast.KindShorthandPropertyAssignment:
			resolved := limitValue(key.Text(), key, typeChecker, 0)
			limit = &resolved
		default:
			limit = unreadableLimit()
		}
	}
	return limit
}

// .take(5) or .limit(5) on the builder chain: before the list call (qb.take(5).getMany()) or after
// it on a builder that runs later (db.select().from(users).limit(5)), but never across a promise step.
func chainLimit(call *ast.Node) *collectionanalysis.Traced {
	stepLimit := func(step string, stepCall *ast.Node) *collectionanalysis.Traced {
		size, ok := collectionanalysis.SmallLiteralValue(astkit.Argument(stepCall, 0))
		if !ok {
			result := unknownTrace("." + step + "() page size")
			return &result
		}
		result := collectionanalysis.Bounded("."+step+"() small literal", size, 0)
		return &result
	}

	for _, inner := range chainCalls(call)[1:] {
		callee := tsx.Unreparse(inner.Expression())
		if ast.IsPropertyAccessExpression(callee) && (callee.Name().Text() == "limit" || callee.Name().Text() == "take") {
			return stepLimit(callee.Name().Text(), inner)
		}
	}
	for top := call; ; {
		access := tsx.Parent(top)
		if access == nil || !ast.IsPropertyAccessExpression(access) {
			break
		}
		stepCall := tsx.Parent(access)
		if stepCall == nil || !ast.IsCallExpression(stepCall) {
			break
		}
		step := access.Name().Text()
		switch step {
		// Calls on the returned promise transform the rows already fetched; a later .limit() is unrelated.
		case "then", "catch", "finally":
			return nil
		case "limit", "take":
			return stepLimit(step, stepCall)
		}
		top = stepCall
	}
	return nil
}

// The limit an ORM list call was given: bounded for a small literal, unknown for a page size or an
// option Loadwise cannot read, undefined when nothing limits it.
func limitOf(call *ast.Node, list *ormListCallInfo, typeChecker *checker.Checker) *collectionanalysis.Traced {
	if list.anyArgument {
		for _, argument := range tsx.Arguments(call) {
			options := ast.SkipOuterExpressions(tsx.Unreparse(argument), ast.OEKAll)
			if !ast.IsObjectLiteralExpression(options) {
				continue
			}
			if limit := effectiveLimit(options, []string{"take", "limit", "first", "top"}, typeChecker, 0); limit != nil {
				return limit
			}
		}
	} else if limitOptions := list.limitOptions; limitOptions != nil {
		if options := astkit.Argument(call, limitOptions.argument); options != nil {
			if limit := effectiveLimit(options, limitOptions.names, typeChecker, 0); limit != nil {
				return limit
			}
		}
	}
	return chainLimit(call)
}

// One query call recognised by the existing ORM recognisers as returning a list of rows.
func ormListCall(call *ast.Node, context *rule.Context) *ormListCallInfo {
	access := tsx.Unreparse(call.Expression())
	if ast.IsPropertyAccessExpression(access) {
		method := access.Name().Text()
		if method == "findMany" {
			if name, _ := PrismaModelName(prismaFileSystem(context), access.Name(), context.Checker); name != "" {
				return &ormListCallInfo{label: "Prisma findMany()", limitOptions: optionsIn("take")}
			}
		}
		if requestsequelize.IsDrizzleRelationalList(access.Name(), context.Checker) {
			return &ormListCallInfo{label: "Drizzle findMany()", limitOptions: optionsIn("limit")}
		}
		switch method {
		case "find", "findAndCount", "findBy", "findAndCountBy", "getMany", "getRawMany":
			if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"typeorm"}) {
				list := &ormListCallInfo{label: "TypeORM " + method + "()"}
				if method == "find" || method == "findAndCount" {
					list.limitOptions = optionsIn("take")
				}
				return list
			}

		case "findAll", "findAndCountAll":
			if perfanalysis.DeclaredInPackage(context.FS(), access, context.Checker, []string{"sequelize", "sequelize-typescript"}) {
				return &ormListCallInfo{label: "Sequelize " + method + "()", limitOptions: optionsIn("limit")}
			}
		}
	}
	if source := ormresolverssql.RowSource(call, context, false); source != nil {
		return &ormListCallInfo{label: string(source.Library) + " query", anyArgument: true}
	}
	return nil
}

// The calls of a builder chain from the outermost step inwards, such as .where(), .from(), .select().
func chainCalls(call *ast.Node) []*ast.Node {
	var calls []*ast.Node
	for current := call; ast.IsCallExpression(current); {
		calls = append(calls, current)
		callee := tsx.Unreparse(current.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			break
		}
		current = ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
	}
	return calls
}

func ormList(call *ast.Node, context *rule.Context) *collectionanalysis.Traced {
	for _, step := range chainCalls(call) {
		list := ormListCall(step, context)
		if list == nil {
			continue
		}
		if limit := limitOf(step, list, context.Checker); limit != nil {
			return limit
		}
		result := collectionanalysis.Large(list.label+" result", "database")
		return &result
	}
	return nil
}
