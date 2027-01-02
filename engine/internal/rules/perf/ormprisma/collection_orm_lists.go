// Recognises a query call (or a builder chain ending in one) that returns a list of rows, and the limit
// it was given: a small literal bounds the list, a page size leaves it unknown, no limit makes it large.
package ormprisma

import (
	"iter"
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/requestsequelize"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/ormresolverssql"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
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

// Keep the binding for the use check instead of resolving the same identifier twice.
func constBinding(expression *ast.Node, typeChecker *checker.Checker) *ast.Symbol {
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
	return symbol
}

const dictionaryLimitReason = "A dictionary can override the page size. Check how many rows callers actually request."

// An open dictionary can change a limit, but its type alone is no
// evidence that a caller actually requests a larger page.
func opaqueLimit(expression *ast.Node, names []string, typeChecker *checker.Checker) *collectionanalysis.Traced {
	valueType := typeChecker.GetTypeAtLocation(expression)
	if valueType.Flags()&unknownTypeFlags != 0 {
		return unreadableLimit()
	}
	wasUnion := valueType.IsUnion()
	if wasUnion {
		// An omitted or null dictionary contributes no properties to the spread.
		valueType = typeChecker.GetNonNullableType(valueType)
		if valueType.IsUnion() {
			if slices.ContainsFunc(valueType.Types(), func(member *checker.Type) bool {
				return openDictionary(member, typeChecker)
			}) {
				return uncertainDictionaryLimit()
			}
			return unreadableLimit()
		}
	}
	for _, name := range names {
		if typeChecker.GetPropertyOfType(valueType, name) != nil {
			return unreadableLimit()
		}
	}
	if !openDictionary(valueType, typeChecker) {
		if wasUnion {
			return unreadableLimit()
		}
		return nil
	}
	if len(names) == 1 && callerRequestsLargePage(expression, names[0], typeChecker) {
		return unreadableLimit()
	}
	return uncertainDictionaryLimit()
}

func openDictionary(valueType *checker.Type, typeChecker *checker.Checker) bool {
	for _, index := range typeChecker.GetIndexInfosOfType(valueType) {
		if index.KeyType().Flags()&checker.TypeFlagsString != 0 {
			return true
		}
	}
	return false
}

func uncertainDictionaryLimit() *collectionanalysis.Traced {
	limit := unknownTrace(dictionaryLimitReason)
	limit.ReviewPageSize = true
	return &limit
}

// A single resolved caller suffices. Require a direct literal and sole
// parameter use so guards, writes and escaped aliases cannot change it.
func callerRequestsLargePage(value *ast.Node, name string, typeChecker *checker.Checker) bool {
	if !ast.IsIdentifier(value) {
		return false
	}
	parameter := astkit.ValueDeclaration(value, typeChecker)
	if parameter == nil || !ast.IsParameterDeclaration(parameter) || parameter.AsParameterDeclaration().DotDotDotToken != nil {
		return false
	}
	owner := parameter.Parent
	if !ast.IsFunctionDeclaration(owner) || owner.Name() == nil ||
		len(coresyntaxast.ReferencesOf(parameter.Name(), owner, typeChecker)) != 1 {
		return false
	}
	parameters := tsx.Parameters(owner)
	if len(parameters) > 0 && ast.IsThisParameter(parameters[0]) {
		parameters = parameters[1:]
	}
	position := slices.Index(parameters, parameter)
	if position < 0 {
		return false
	}
	file := ast.GetSourceFileOfNode(owner)
	for _, reference := range coresyntaxast.ReferencesOf(owner.Name(), file.AsNode(), typeChecker) {
		call := reference.Parent
		if !ast.IsCallExpression(call) || call.Expression() != reference {
			continue
		}
		arguments := tsx.Arguments(call)
		if slices.ContainsFunc(arguments[:min(position+1, len(arguments))], ast.IsSpreadElement) {
			continue
		}
		argument := parameter.Initializer()
		if position < len(arguments) {
			supplied := ast.SkipOuterExpressions(arguments[position], ast.OEKAll)
			if !ast.IsVoidExpression(supplied) && !coresyntaxast.IsUnshadowedGlobal(supplied, "undefined", typeChecker) {
				argument = supplied
			}
		}
		if argument == nil || !ast.IsObjectLiteralExpression(argument) {
			continue
		}
		property, unknown := coresyntaxast.EffectiveProperty(argument, name, nil, 0)
		if unknown || property == nil || !ast.IsPropertyAssignment(property) || !ast.IsNumericLiteral(property.Initializer()) {
			continue
		}
		if count, ok := jskit.ToNumber(property.Initializer().Text()); ok && count > collectionanalysis.SMALL_COLLECTION_LIMIT {
			return true
		}
	}
	return false
}

func limitValue(name string, value *ast.Node, typeChecker *checker.Checker, hops int) collectionanalysis.Traced {
	if hops < maxOptionAliasHops {
		if binding := constBinding(ast.SkipOuterExpressions(value, ast.OEKAll), typeChecker); binding != nil {
			return limitValue(name, tsx.Unreparse(binding.ValueDeclaration.Initializer()), typeChecker, hops+1)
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

type optionUses struct {
	direct      *ast.Node
	multiple    bool
	spreadName  string
	spreadHops  int
	spreadLimit *collectionanalysis.Traced
}

var optionUsesKey = rule.NewKey[map[*ast.Symbol]optionUses]("ormprisma.pagination-uses")

// Summarize once per binding. Each spread of the same options object must
// not revisit every other spread. Only the query being traced may consume it.
func aliasLimit(value *ast.Node, symbol *ast.Symbol, names []string, typeChecker *checker.Checker, hops int) *collectionanalysis.Traced {
	cache := optionUsesKey.InChecker(typeChecker, func() map[*ast.Symbol]optionUses {
		return make(map[*ast.Symbol]optionUses)
	})
	uses, known := cache[symbol]
	if !known {
		uses = collectOptionUses(symbol, typeChecker)
		cache[symbol] = uses
	}
	if uses.multiple || (uses.direct != nil && uses.direct != value) {
		if openDictionary(typeChecker.GetTypeAtLocation(value), typeChecker) {
			return uncertainDictionaryLimit()
		}
		return unreadableLimit()
	}
	// Spreads can share a result when the binding has no direct uses.
	// Both the ORM field and remaining alias budget affect that result.
	share := uses.direct == nil && len(names) == 1 && hops > 0
	if share && uses.spreadName == names[0] && uses.spreadHops == hops {
		return uses.spreadLimit
	}
	limit := effectiveLimit(tsx.Unreparse(symbol.ValueDeclaration.Initializer()), names, typeChecker, hops+1)
	if share {
		uses.spreadName, uses.spreadHops, uses.spreadLimit = names[0], hops, limit
		cache[symbol] = uses
	}
	return limit
}

func collectOptionUses(symbol *ast.Symbol, typeChecker *checker.Checker) optionUses {
	declaration := symbol.ValueDeclaration
	if ast.GetCombinedModifierFlags(declaration)&ast.ModifierFlagsExport != 0 {
		return optionUses{multiple: true}
	}
	scope := tsx.FindAncestor(declaration, func(node *ast.Node) bool {
		return ast.IsFunctionLike(node) || ast.IsSourceFile(node)
	})
	references, _ := sharedmisc.ScopeIdentifiers(typeChecker, scope).Get(declaration.Name().Text())
	var uses optionUses
	for _, reference := range references {
		if reference == declaration.Name() || ast.IsSpreadAssignment(reference.Parent) ||
			sharedmisc.IsTypeOnlyReference(reference) || sharedmisc.ReferenceSymbol(reference, typeChecker) != symbol ||
			readsOptionProperty(reference, declaration.Initializer()) {
			continue
		}
		if uses.direct != nil {
			return optionUses{multiple: true}
		}
		uses.direct = reference
	}
	return uses
}

// Reading a plain data field does not expose the options object. An
// accessor, on the other hand, could return or mutate its receiver.
func readsOptionProperty(reference, initializer *ast.Node) bool {
	access := reference.Parent
	if !ast.IsPropertyAccessExpression(access) || access.Expression() != reference {
		return false
	}
	// Passing a field as an argument reads its value. Invoking it as a
	// method also hands the receiver to the callee.
	parent := access.Parent
	if !(ast.IsVariableDeclaration(parent) && parent.Initializer() == access) &&
		!(ast.IsCallExpression(parent) && parent.Expression() != access) {
		return false
	}
	object := ast.SkipOuterExpressions(initializer, ast.OEKAll)
	if !ast.IsObjectLiteralExpression(object) {
		return false
	}
	property, _ := coresyntaxast.EffectiveProperty(object, access.Name().Text(), nil, 0)
	return property != nil && (ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property))
}

// The limit an options value ends up with under JavaScript property order: a later property or spread
// overrides an earlier one. Undefined when no limit is set; unknown when a spread or value may set one.
func effectiveLimit(options *ast.Node, names []string, typeChecker *checker.Checker, hops int) *collectionanalysis.Traced {
	value := ast.SkipOuterExpressions(options, ast.OEKAll)
	if hops < maxOptionAliasHops {
		if binding := constBinding(value, typeChecker); binding != nil {
			return aliasLimit(value, binding, names, typeChecker, hops)
		}
	}
	if !ast.IsObjectLiteralExpression(value) {
		return opaqueLimit(value, names, typeChecker)
	}
	var limit *collectionanalysis.Traced
	for _, property := range value.Properties() {
		// Even an unrelated getter can change this.take when a spread reads it.
		if ast.IsGetAccessorDeclaration(property) {
			return unreadableLimit()
		}
		if ast.IsSpreadAssignment(property) {
			if spread := effectiveLimit(tsx.Unreparse(property.Expression()), names, typeChecker, hops+1); spread != nil {
				limit = spread
			}
			continue
		}
		name, known := coresyntaxast.StaticPropertyName(property.Name(), typeChecker)
		if !known && property.Name() != nil && ast.IsComputedPropertyName(property.Name()) {
			limit = unreadableLimit()
			continue
		}
		if !slices.Contains(names, name) {
			continue
		}
		switch property.Kind {
		case ast.KindPropertyAssignment:
			resolved := limitValue(name, tsx.Unreparse(property.Initializer()), typeChecker, 0)
			limit = &resolved
		case ast.KindShorthandPropertyAssignment:
			resolved := limitValue(name, property.Name(), typeChecker, 0)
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

	for inner := range chainCalls(call) {
		if inner == call {
			continue
		}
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
func chainCalls(call *ast.Node) iter.Seq[*ast.Node] {
	return func(yield func(*ast.Node) bool) {
		for current := call; ast.IsCallExpression(current); {
			if !yield(current) {
				return
			}
			callee := tsx.Unreparse(current.Expression())
			if !ast.IsPropertyAccessExpression(callee) {
				return
			}
			current = ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)
		}
	}
}

func ormList(call *ast.Node, context *rule.Context) *collectionanalysis.Traced {
	for step := range chainCalls(call) {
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
