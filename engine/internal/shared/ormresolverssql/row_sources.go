// Port of lib/performance/orm/row-sources.ts.
package ormresolverssql

import (
	"math"
	"regexp"
	"slices"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/requestsequelize"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	sqltokens "github.com/microsoft/typescript-go/loadwise/internal/shared/sql"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

var (
	knexPackages      = []string{"knex"}
	objectionPackages = []string{"objection"}
	mongodbPackages   = []string{"mongodb"}
	sqlitePackages    = []string{"better-sqlite3", "@types/better-sqlite3"}
)

var mongoCountUnsupportedOperators = map[string]bool{"$where": true, "$near": true, "$nearSphere": true}

// Go's regexp is enough here: the character classes are spelled out and the pattern has no `.`, `\s` or `\b`.
var plainIdentifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var (
	builderFilters = map[string]bool{"where": true, "andWhere": true, "orWhere": true, "whereIn": true, "whereNull": true, "whereNotNull": true}
	builderJoins   = map[string]bool{"join": true, "innerJoin": true, "leftJoin": true}
	mongooseSteps  = map[string]bool{"lean": true, "exec": true, "sort": true, "select": true, "populate": true}
	drizzleSteps   = map[string]bool{"from": true, "where": true, "orderBy": true, "execute": true, "all": true, "join": true, "innerJoin": true, "leftJoin": true}
	kyselySteps    = map[string]bool{"selectAll": true, "select": true, "where": true, "orderBy": true, "join": true, "innerJoin": true, "leftJoin": true}
	objectionSteps = map[string]bool{"where": true, "andWhere": true, "orWhere": true, "whereIn": true, "whereNull": true, "whereNotNull": true, "orderBy": true, "select": true, "withGraphFetched": true}
)

var (
	sqlLiteralBrackets = jsre.MustCompile("\\[[^\\]]*\\]?|`[^`]*`", "g")
	backtickIdentifier = jsre.MustCompile("`[^`]*`", "g")
)

type packageTypeCheck = func(node *ast.Node, packages []string, typeNames []string) bool

// packageTypeCheckers holds the per-file isPackageType of the performance context (createPackageTypeChecker).
var packageTypeCheckers = rule.NewKey[packageTypeCheck]("ormresolverssql.isPackageType")

// isPackageType is context.isPackageType of the performance rule context.
// TODO(H-model): PerformanceRuleContext has no IsPackageType member and RowSource takes *rule.Context, so the checker
// is created here, once per file.
func isPackageType(context *rule.Context, node *ast.Node, packages []string, typeNames []string) bool {
	check := packageTypeCheckers.InFile(context, func() packageTypeCheck {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(node, packages, typeNames)
}

func skipOuterExpressions(node *ast.Node) *ast.Node {
	return ast.SkipOuterExpressions(node, ast.OEKAll)
}

func ownerIs(owner *string, expected string) bool {
	return owner != nil && *owner == expected
}

func argumentAt(args []*ast.Node, index int) *ast.Node {
	if index < len(args) {
		return args[index]
	}
	return nil
}

// MaskSqlLiteralsAndComments is maskSqlLiteralsAndComments of row-sources.ts.
func MaskSqlLiteralsAndComments(sql string) string {
	// SQLite also quotes identifiers with `[...]` and `` `...` ``, which are not clause keywords.
	code := SqlCodeWithIdentifiers(sql, false)
	// After an unmatched opening bracket, backticks can still quote identifiers.
	return sqlLiteralBrackets.Replace(code, func(match *jsre.Match) string {
		token := match.Groups[0]
		if strings.HasPrefix(token, "[") && !strings.HasSuffix(token, "]") {
			return backtickIdentifier.Replace(token, func(*jsre.Match) string { return `""` })
		}
		return `""`
	})
}

func stripParenthesizedSql(maskedSql string) string {
	var result strings.Builder
	depth := 0
	for _, character := range maskedSql {
		if character == '(' {
			if depth == 0 {
				result.WriteByte('(')
			}
			depth++
		} else if character == ')' {
			if depth > 0 {
				depth--
			}
			if depth == 0 {
				result.WriteByte(')')
			}
		} else if depth == 0 {
			result.WriteRune(character)
		}
	}
	return result.String()
}

// MaskOuterSql is maskOuterSql of row-sources.ts.
func MaskOuterSql(sql string) string {
	return stripParenthesizedSql(MaskSqlLiteralsAndComments(sql))
}

type chainState struct {
	filters    []model.FilterTerm
	projected  bool
	aggregated bool
	joined     bool
	method     *ast.Node
}

func source(library model.RowLibrary, method *ast.Node, state *chainState) *model.RowSource {
	if state == nil {
		state = &chainState{}
	}
	filters := state.filters
	if filters == nil {
		filters = []model.FilterTerm{}
	}
	return &model.RowSource{
		Library:    library,
		Method:     method,
		Filters:    filters,
		Projected:  state.projected,
		Aggregated: state.aggregated,
		Joined:     state.joined,
	}
}

// The keys of a plain options literal, or false when it has spreads, computed keys or keys
// outside `allowed`.
func optionsOf(argument *ast.Node, allowed []string) (map[string]*ast.Node, bool) {
	options := map[string]*ast.Node{}
	if argument == nil {
		return options, true
	}
	literal := skipOuterExpressions(argument)
	if !ast.IsObjectLiteralExpression(literal) {
		return nil, false
	}
	for _, property := range literal.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil, false
		}
		name := property.Name()
		if ast.IsComputedPropertyName(name) || !slices.Contains(allowed, name.Text()) {
			return nil, false
		}
		if ast.IsPropertyAssignment(property) {
			options[name.Text()] = property.Initializer()
		} else {
			options[name.Text()] = name
		}
	}
	return options, true
}

// OnlyOptionKeys is onlyOptionKeys of row-sources.ts; args are Expression nodes.
func OnlyOptionKeys(args []*ast.Node, allowed []string) bool {
	if len(args) > 1 {
		return false
	}
	_, ok := optionsOf(argumentAt(args, 0), allowed)
	return ok
}

func filterTerm(filter *ast.Node, readAlternatives bool) model.FilterTerm {
	value := skipOuterExpressions(filter)
	if ast.IsObjectLiteralExpression(value) {
		return model.FilterTerm{Kind: model.FilterTermKindObject, Node: value}
	}
	if readAlternatives && ast.IsArrayLiteralExpression(value) && len(value.Elements()) > 0 &&
		!slices.ContainsFunc(value.Elements(), func(element *ast.Node) bool { return !ast.IsObjectLiteralExpression(element) }) {
		return model.FilterTerm{Kind: model.FilterTermKindOpaque, ReadableAlternatives: value.Elements()}
	}
	return model.FilterTerm{Kind: model.FilterTermKindOpaque}
}

// DeclaringType is declaringType of row-sources.ts; name is a MemberName node.
// The class or interface declaring the called method, such as `EntityManager`.
// The second result is false where the TypeScript returns undefined.
func DeclaringType(name *ast.Node, typeChecker *checker.Checker) (string, bool) {
	symbol := typeChecker.GetSymbolAtLocation(name)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return "", false
	}
	owner := tsx.Parent(symbol.Declarations[0])
	if owner != nil && (ast.IsClassDeclaration(owner) || ast.IsInterfaceDeclaration(owner)) {
		ownerName := owner.Name()
		if ownerName == nil {
			return "", false
		}
		return ownerName.Text(), true
	}
	return "", false
}

func ormOwner(access *ast.Node, typeChecker *checker.Checker) *string {
	owner := relcore.MethodOwner(access.Name(), typeChecker)
	if (owner != nil && *owner != "") || typeChecker.GetSymbolAtLocation(access.Name()) != nil {
		return owner
	}
	if typeormOwner := relcore.DeclaredTypeormOwner(access.Expression(), typeChecker); typeormOwner != nil {
		return typeormOwner
	}
	return relcore.DeclaredMikroOrmOwner(access.Expression(), typeChecker, nil)
}

func typeormSource(call *ast.Node, access *ast.Node, typeChecker *checker.Checker) *model.RowSource {
	name := access.Name().Text()
	if (name != "find" && name != "findBy") || !ownerIs(ormOwner(access, typeChecker), "TypeORM") {
		return nil
	}
	args := call.Arguments()
	if name == "findBy" {
		if len(args) == 1 {
			return source(model.RowLibraryTypeORM, access.Name(), &chainState{filters: []model.FilterTerm{filterTerm(args[0], true)}})
		}
		return nil
	}
	if len(args) > 1 {
		return nil
	}
	options, ok := optionsOf(argumentAt(args, 0), []string{"where", "order", "relations", "select"})
	if !ok {
		return nil
	}
	state := &chainState{filters: []model.FilterTerm{}}
	if where := options["where"]; where != nil {
		state.filters = []model.FilterTerm{filterTerm(where, true)}
	}
	_, state.projected = options["select"]
	_, state.joined = options["relations"]
	return source(model.RowLibraryTypeORM, access.Name(), state)
}

var drizzleColumnTypes = jsre.MustCompile(`(?:^|Pg|MySql|SQLite|Any|AnyPg|AnyMySql|AnySQLite)Column$`, "")

// symbolOrAliasName is `type.getSymbol()?.name ?? type.aliasSymbol?.name`; "" when both are undefined.
func symbolOrAliasName(typ *checker.Type) string {
	if symbol := typ.Symbol(); symbol != nil {
		return symbol.Name
	}
	if alias := typ.Alias().Symbol(); alias != nil {
		return alias.Name
	}
	return ""
}

// baseTypesOf is checker.getBaseTypes of the TypeScript adapter: class and interface types only.
func baseTypesOf(typ *checker.Type, typeChecker *checker.Checker) []*checker.Type {
	if typ.ObjectFlags()&checker.ObjectFlagsClassOrInterface == 0 {
		return nil
	}
	return typeChecker.GetBaseTypes(typ)
}

func isDrizzleColumnType(typ *checker.Type, typeChecker *checker.Checker) bool {
	symbolName := symbolOrAliasName(typ)
	if symbolName != "" && drizzleColumnTypes.Test(symbolName) {
		return true
	}
	if typ.Flags()&checker.TypeFlagsObject != 0 {
		return slices.ContainsFunc(baseTypesOf(typ, typeChecker), func(base *checker.Type) bool {
			baseName := symbolOrAliasName(base)
			return baseName != "" && drizzleColumnTypes.Test(baseName)
		})
	}
	return false
}

func isSqlOrAggregateType(typ *checker.Type, typeChecker *checker.Checker) bool {
	symbolName := symbolOrAliasName(typ)
	if symbolName == "SQL" || symbolName == "Aliased" {
		return true
	}
	if len(typeChecker.GetCallSignatures(typ)) > 0 {
		return true
	}
	if typ.Flags()&checker.TypeFlagsObject != 0 {
		return slices.ContainsFunc(baseTypesOf(typ, typeChecker), func(base *checker.Type) bool {
			baseName := symbolOrAliasName(base)
			return baseName == "SQL" || baseName == "Aliased"
		})
	}
	return false
}

func isDrizzleColumnExpression(expression *ast.Node, fromTables map[string]bool, fromSymbols map[*ast.Symbol]bool, typeChecker *checker.Checker) bool {
	expr := skipOuterExpressions(expression)
	if ast.IsIdentifier(expr) {
		typ := typeChecker.GetTypeAtLocation(expr)
		if isDrizzleColumnType(typ, typeChecker) {
			return true
		}
		resolved := sharedmisc.ConstInitializer(expr, typeChecker)
		if resolved == nil {
			return false
		}
		expr = skipOuterExpressions(resolved)
	}
	if !ast.IsPropertyAccessExpression(expr) {
		return false
	}
	typ := typeChecker.GetTypeAtLocation(expr)
	if isDrizzleColumnType(typ, typeChecker) {
		return true
	}
	if isSqlOrAggregateType(typ, typeChecker) {
		return false
	}
	target := skipOuterExpressions(expr.Expression())
	targetSymbol := typeChecker.GetSymbolAtLocation(target)
	return (targetSymbol != nil && fromSymbols[targetSymbol]) || (ast.IsIdentifier(target) && fromTables[target.Text()])
}

func isPlainDrizzleSelect(args []*ast.Node, fromTables map[string]bool, fromSymbols map[*ast.Symbol]bool, typeChecker *checker.Checker) bool {
	if len(args) == 0 {
		return true
	}
	if len(args) != 1 {
		return false
	}
	value := skipOuterExpressions(args[0])
	if !ast.IsObjectLiteralExpression(value) {
		return false
	}
	return !slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool {
		if ast.IsPropertyAssignment(property) {
			return !isDrizzleColumnExpression(property.Initializer(), fromTables, fromSymbols, typeChecker)
		}
		if ast.IsShorthandPropertyAssignment(property) {
			return !isDrizzleColumnExpression(property.Name(), fromTables, fromSymbols, typeChecker)
		}
		return true
	})
}

func sequelizeSource(call *ast.Node, access *ast.Node, typeChecker *checker.Checker) *model.RowSource {
	args := call.Arguments()
	if access.Name().Text() != "findAll" || !ownerIs(ormOwner(access, typeChecker), "Sequelize") || len(args) > 1 {
		return nil
	}
	options, ok := optionsOf(argumentAt(args, 0), []string{"where", "order", "attributes", "include", "raw"})
	if !ok {
		return nil
	}
	where := options["where"]
	attributes := options["attributes"]
	state := &chainState{filters: []model.FilterTerm{}}
	if where != nil {
		state.filters = []model.FilterTerm{filterTerm(where, false)}
	}
	state.projected = attributes != nil
	state.aggregated = selectionMayAggregate(attributes)
	_, state.joined = options["include"]
	return source(model.RowLibrarySequelize, access.Name(), state)
}

// `Model.find(filter)`, optionally chained through lean, sort, select, populate and exec.
func mongooseSource(call *ast.Node, typeChecker *checker.Checker) *model.RowSource {
	state := &chainState{}
	current := call
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(current.Expression()) {
		access := current.Expression()
		owner := relcore.MethodOwner(access.Name(), typeChecker)
		name := access.Name().Text()
		if name == "find" && ownerIs(owner, "Mongoose Model") {
			args := current.Arguments()
			filter, projection := argumentAt(args, 0), argumentAt(args, 1)
			if len(args) > 2 {
				return nil
			}
			found := &chainState{joined: state.joined, projected: state.projected || projection != nil, filters: []model.FilterTerm{}}
			if filter != nil {
				found.filters = []model.FilterTerm{filterTerm(filter, false)}
			}
			return source(model.RowLibraryMongoose, access.Name(), found)
		}
		if !mongooseSteps[name] || !ownerIs(owner, "Mongoose Query") {
			return nil
		}
		if name == "select" {
			state.projected = true
		}
		if name == "populate" {
			state.joined = true
		}
		current = skipOuterExpressions(access.Expression())
	}
	return nil
}

// EntityManager takes an entity first. findAll carries its optional filter inside the options.
func mikroOrmSource(call *ast.Node, access *ast.Node, typeChecker *checker.Checker) *model.RowSource {
	name := access.Name().Text()
	if (name != "find" && name != "findAll") || !ownerIs(ormOwner(access, typeChecker), "MikroORM") {
		return nil
	}
	owner, _ := DeclaringType(access.Name(), typeChecker)
	entityArguments := -1
	if strings.HasSuffix(owner, "EntityManager") {
		entityArguments = 1
	} else if strings.HasSuffix(owner, "EntityRepository") {
		entityArguments = 0
	}
	if entityArguments < 0 {
		return nil
	}
	optionsIndex := entityArguments
	if name == "find" {
		optionsIndex++
	}
	args := call.Arguments()
	if len(args) < optionsIndex || len(args) > optionsIndex+1 {
		return nil
	}
	allowed := []string{"orderBy", "populate", "fields"}
	if name == "findAll" {
		allowed = append(allowed, "where")
	}
	options, ok := optionsOf(argumentAt(args, optionsIndex), allowed)
	if !ok {
		return nil
	}
	var where *ast.Node
	if name == "findAll" {
		where = options["where"]
	} else {
		where = argumentAt(args, entityArguments)
	}
	state := &chainState{filters: []model.FilterTerm{}}
	if where != nil {
		state.filters = []model.FilterTerm{filterTerm(where, false)}
	}
	_, state.projected = options["fields"]
	_, state.joined = options["populate"]
	return source(model.RowLibraryMikroORM, access.Name(), state)
}

// literalText is the text of a string literal argument; false where the TypeScript returns undefined.
func literalText(argument *ast.Node) (string, bool) {
	if argument == nil {
		return "", false
	}
	value := skipOuterExpressions(argument)
	if ast.IsStringLiteralLike(value) {
		return value.Text(), true
	}
	return "", false
}

// nonEmptyLiteralText is the truthiness of `literalText(argument)`: defined and not the empty string.
func nonEmptyLiteralText(argument *ast.Node) bool {
	text, ok := literalText(argument)
	return ok && text != ""
}

func lastDotSegment(text string) string {
	segments := strings.Split(text, ".")
	return segments[len(segments)-1]
}

// The last segment of a literal column name, or false when the source cannot read it.
func columnSegment(argument *ast.Node) (string, bool) {
	text, ok := literalText(argument)
	if !ok {
		return "", false
	}
	return lastDotSegment(text), true
}

func isPlainColumnSegment(segment string, allowWildcard bool) bool {
	if allowWildcard && segment == "*" {
		return true
	}
	unquoted := segment
	if (strings.HasPrefix(segment, `"`) && strings.HasSuffix(segment, `"`)) ||
		(strings.HasPrefix(segment, "`") && strings.HasSuffix(segment, "`")) {
		unquoted = jskit.Slice(segment, 1, -1)
	}
	return plainIdentifier.MatchString(unquoted)
}

var columnAlias = jsre.MustCompile(`\sas\s+([^\s]+)$`, "i")

func isPlainColumnText(text string) bool {
	trimmed := jskit.Trim(text)
	aliasMatch := columnAlias.Exec(trimmed)
	if aliasMatch != nil && !isPlainColumnSegment(aliasMatch.Groups[1], false) {
		return false
	}
	target := trimmed
	if aliasMatch != nil {
		target = jskit.Trim(trimmed[:aliasMatch.Index])
	}
	parts := strings.Split(target, ".")
	for index, part := range parts {
		if !isPlainColumnSegment(part, index == len(parts)-1) {
			return false
		}
	}
	return len(parts) > 0
}

func isPlainColumn(expression *ast.Node) bool {
	column, ok := literalText(expression)
	return ok && isPlainColumnText(column)
}

func isPlainColumnTuple(expression *ast.Node) bool {
	value := skipOuterExpressions(expression)
	if !ast.IsArrayLiteralExpression(value) || len(value.Elements()) != 2 {
		return false
	}
	column, alias := value.Elements()[0], value.Elements()[1]
	aliasName, aliasOk := literalText(alias)
	return !ast.IsSpreadElement(column) && isPlainColumn(column) && aliasOk && isPlainColumnSegment(aliasName, false)
}

func selectionMayAggregate(expression *ast.Node) bool {
	if expression == nil {
		return false
	}
	value := skipOuterExpressions(expression)
	if !ast.IsArrayLiteralExpression(value) {
		return true
	}
	return slices.ContainsFunc(value.Elements(), func(element *ast.Node) bool {
		return ast.IsSpreadElement(element) || !(isPlainColumn(element) || isPlainColumnTuple(element))
	})
}

func isPlainSelectArgument(argument *ast.Node) bool {
	if isPlainColumn(argument) {
		return true
	}
	value := skipOuterExpressions(argument)
	if ast.IsArrayLiteralExpression(value) {
		return !slices.ContainsFunc(value.Elements(), func(element *ast.Node) bool {
			return ast.IsSpreadElement(element) || !isPlainColumn(element)
		})
	}
	if ast.IsObjectLiteralExpression(value) {
		return !slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool {
			return !(ast.IsPropertyAssignment(property) && !ast.IsComputedPropertyName(property.Name()) && isPlainColumn(property.Initializer()))
		})
	}
	return false
}

// A `where` call of Knex, Objection or Kysely: an object filter, `(column, value)`, or `(column, op,
// value)`.
func builderFilter(where *ast.Node, name string) model.FilterTerm {
	args := where.Arguments()
	if name == "whereNull" || name == "whereNotNull" {
		term := model.FilterTerm{Kind: model.FilterTermKindNullPredicate}
		if column, ok := columnSegment(argumentAt(args, 0)); ok {
			term.Column = &column
		}
		notNull := name == "whereNotNull"
		term.NotNull = &notNull
		return term
	}
	first := argumentAt(args, 0)
	column, columnOk := literalText(first)
	if !columnOk {
		if first != nil && name == "where" && len(args) == 1 {
			return filterTerm(first, false)
		}
		return model.FilterTerm{Kind: model.FilterTermKindOpaque}
	}
	operator, operatorOk := "=", true
	if len(args) == 3 {
		operator, operatorOk = literalText(args[1])
	}
	equality := name != "whereIn" && operatorOk && (operator == "=" || operator == "==")
	var value *ast.Node
	if equality {
		if len(args) == 3 {
			value = args[2]
		} else {
			value = argumentAt(args, 1)
		}
	}
	return model.FilterTerm{Kind: model.FilterTermKindColumn, Name: lastDotSegment(column), Equality: equality, Value: value}
}

// Records one builder step; false when the step may change cardinality or the step is unknown.
func recordBuilderStep(state *chainState, step *ast.Node, name string) bool {
	if builderFilters[name] {
		alternative := name == "orWhere"
		builderName := name
		if alternative {
			builderName = "where"
		}
		term := builderFilter(step, builderName)
		if alternative && term.Kind == model.FilterTermKindOpaque {
			return false
		}
		if term.Kind == model.FilterTermKindObject && len(term.Node.Properties()) == 0 {
			return true
		}
		state.filters = append(state.filters, term)
		// Call chains are walked backwards. This separates the current group from earlier conditions.
		if alternative {
			state.filters = append(state.filters, model.FilterTerm{Kind: model.FilterTermKindOr})
		}
	} else if name == "select" {
		selectsColumns := slices.ContainsFunc(step.Arguments(), func(argument *ast.Node) bool {
			text, ok := literalText(argument)
			return !(ok && text == "*")
		})
		state.projected = state.projected || selectsColumns
		if selectsColumns && slices.ContainsFunc(step.Arguments(), func(argument *ast.Node) bool { return !isPlainSelectArgument(argument) }) {
			state.aggregated = true
		}
	} else if builderJoins[name] || name == "withGraphFetched" {
		state.joined = true
	} else if name != "orderBy" && name != "selectAll" && name != "from" && name != "table" && name != "execute" {
		return false
	}
	return true
}

func emptyState() *chainState {
	return &chainState{filters: []model.FilterTerm{}}
}

// `knex('table')...` or `knex.select(...).from('table')...`, awaited.
func knexSource(call *ast.Node, context *rule.Context) *model.RowSource {
	state := emptyState()
	table := false
	current := call
	for ast.IsCallExpression(current) {
		callee := current.Expression()
		args := current.Arguments()
		if ast.IsIdentifier(callee) {
			if !nonEmptyLiteralText(argumentAt(args, 0)) || len(args) != 1 {
				return nil
			}
			if !isPackageType(context, callee, knexPackages, relcore.KnexDatabaseTypes) {
				return nil
			}
			method := state.method
			if method == nil {
				method = callee
			}
			return source(model.RowLibraryKnex, method, state)
		}
		if !ast.IsPropertyAccessExpression(callee) || !ownerIs(relcore.MethodOwner(callee.Name(), context.Checker), "Knex") {
			return nil
		}
		name := callee.Name().Text()
		if state.method == nil {
			state.method = callee.Name()
		}
		if name == "from" || name == "table" {
			table = len(args) == 1 && nonEmptyLiteralText(args[0])
		}
		if !recordBuilderStep(state, current, name) {
			return nil
		}
		if isPackageType(context, callee.Expression(), knexPackages, relcore.KnexDatabaseTypes) {
			if table {
				return source(model.RowLibraryKnex, state.method, state)
			}
			return nil
		}
		current = skipOuterExpressions(callee.Expression())
	}
	return nil
}

// `db.selectFrom('table').selectAll().where(...).execute()`.
func kyselySource(call *ast.Node, access *ast.Node, typeChecker *checker.Checker) *model.RowSource {
	if access.Name().Text() != "execute" || !ownerIs(relcore.MethodOwner(access.Name(), typeChecker), "Kysely") {
		return nil
	}
	state := emptyState()
	selected := false
	current := skipOuterExpressions(access.Expression())
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(current.Expression()) {
		step := current.Expression()
		if !ownerIs(relcore.MethodOwner(step.Name(), typeChecker), "Kysely") {
			return nil
		}
		name := step.Name().Text()
		if name == "selectFrom" {
			if selected && len(current.Arguments()) == 1 && nonEmptyLiteralText(current.Arguments()[0]) {
				return source(model.RowLibraryKysely, access.Name(), state)
			}
			return nil
		}
		if !kyselySteps[name] || !recordBuilderStep(state, current, name) {
			return nil
		}
		selected = selected || name == "select" || name == "selectAll"
		current = skipOuterExpressions(step.Expression())
	}
	return nil
}

// The terms of a Drizzle `where`: `eq(table.column, value)`, possibly inside `and(...)`.
func drizzleFilter(condition *ast.Node, filters *[]model.FilterTerm) {
	value := skipOuterExpressions(condition)
	if ast.IsCallExpression(value) && ast.IsIdentifier(value.Expression()) {
		args := value.Arguments()
		column := argumentAt(args, 0)
		if value.Expression().Text() == "and" {
			for _, argument := range args {
				drizzleFilter(argument, filters)
			}
			return
		}
		if value.Expression().Text() == "eq" && column != nil && ast.IsPropertyAccessExpression(column) {
			*filters = append(*filters, model.FilterTerm{Kind: model.FilterTermKindColumn, Name: column.Name().Text(), Equality: true, Value: argumentAt(args, 1)})
			return
		}
	}
	*filters = append(*filters, model.FilterTerm{Kind: model.FilterTermKindOpaque})
}

func drizzleSource(call *ast.Node, context *rule.Context) *model.RowSource {
	typeChecker := context.Checker
	query := requestsequelize.ExecutedQueryIn(context.FS(), call, typeChecker)
	if query == nil || query.Root.Text() != "select" || query.HasSetOperation {
		return nil
	}
	state := emptyState()
	fromTables := map[string]bool{}
	fromSymbols := map[*ast.Symbol]bool{}
	for _, step := range query.Steps {
		if !drizzleSteps[step.Name] {
			return nil
		}
		if builderJoins[step.Name] {
			state.joined = true
		}
		stepArguments := step.Call.Arguments()
		if step.Name == "from" && len(stepArguments) > 0 {
			table := skipOuterExpressions(stepArguments[0])
			if ast.IsIdentifier(table) {
				fromTables[table.Text()] = true
			}
			if symbol := typeChecker.GetSymbolAtLocation(table); symbol != nil {
				fromSymbols[symbol] = true
			}
		}
		if step.Name == "where" && len(stepArguments) > 0 {
			drizzleFilter(stepArguments[0], &state.filters)
		}
	}
	selectArgs := query.Root.Parent.Parent.Arguments()
	state.projected = len(selectArgs) > 0
	state.aggregated = state.projected && !isPlainDrizzleSelect(selectArgs, fromTables, fromSymbols, typeChecker)
	return source(model.RowLibraryDrizzle, query.Root, state)
}

// `Model.query().where(...).orderBy(...)`, awaited.
func objectionSource(call *ast.Node, context *rule.Context) *model.RowSource {
	if !isPackageType(context, call, objectionPackages, []string{"QueryBuilder"}) {
		return nil
	}
	state := emptyState()
	current := call
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(current.Expression()) {
		step := current.Expression()
		name := step.Name().Text()
		if state.method == nil {
			state.method = step.Name()
		}
		if name == "query" {
			if len(current.Arguments()) <= 1 {
				return source(model.RowLibraryObjection, state.method, state)
			}
			return nil
		}
		if !objectionSteps[name] || !recordBuilderStep(state, current, name) {
			return nil
		}
		current = skipOuterExpressions(step.Expression())
	}
	return nil
}

// `collection.find(filter).sort(...).toArray()`.
func mongoCountProjection(options *ast.Node) bool {
	projectionOptions, ok := optionsOf(options, []string{"projection"})
	if !ok {
		return false
	}
	projection := projectionOptions["projection"]
	if projection == nil {
		return false
	}
	literal := skipOuterExpressions(projection)
	if !ast.IsObjectLiteralExpression(literal) {
		return false
	}
	modes := map[string]bool{}
	for _, property := range literal.Properties() {
		if !ast.IsPropertyAssignment(property) || ast.IsComputedPropertyName(property.Name()) {
			return false
		}
		flag := skipOuterExpressions(property.Initializer())
		if !ast.IsNumericLiteral(flag) || (flag.Text() != "0" && flag.Text() != "1") {
			return false
		}
		if property.Name().Text() != "_id" {
			modes[flag.Text()] = true
		}
	}
	return len(modes) <= 1
}

// A filter can name the same alias twice (`{ $and: [f0, f0] }`) and each name would otherwise walk
// that initializer again, so completed results are cached; `active` still tracks the current path so
// a self-referential alias cannot recurse forever.
type mongoCountScan struct {
	active     map[*ast.Node]int
	results    map[*ast.Node]bool
	cycleDepth int
}

func isSafeMongoCountProperty(property *ast.Node, projected bool, typeChecker *checker.Checker, scan *mongoCountScan) bool {
	if ast.IsPropertyAssignment(property) || ast.IsShorthandPropertyAssignment(property) {
		// The TypeScript passes no checker, so a computed key is not resolved through a const.
		name, named := coresyntaxast.StaticPropertyName(property.Name(), nil)
		if !named {
			if projected {
				return false
			}
		} else if mongoCountUnsupportedOperators[name] {
			return false
		}
		next := property.Name()
		if ast.IsPropertyAssignment(property) {
			next = property.Initializer()
		}
		return isSafeMongoCountValue(next, projected, typeChecker, scan, false)
	}
	if ast.IsSpreadAssignment(property) {
		return !projected && isSafeMongoCountValue(property.Expression(), projected, typeChecker, scan, false)
	}
	if projected {
		return false
	}
	name, named := coresyntaxast.StaticPropertyName(property.Name(), nil)
	return !named || !mongoCountUnsupportedOperators[name]
}

func isSafeMongoCountPrimitive(value *ast.Node) bool {
	return ast.IsStringLiteral(value) ||
		ast.IsNoSubstitutionTemplateLiteral(value) ||
		ast.IsTemplateExpression(value) ||
		ast.IsNumericLiteral(value) ||
		ast.IsBigIntLiteral(value) ||
		ast.IsRegularExpressionLiteral(value) ||
		value.Kind == ast.KindTrueKeyword ||
		value.Kind == ast.KindFalseKeyword ||
		value.Kind == ast.KindNullKeyword
}

func isSafeMongoCountValue(expression *ast.Node, projected bool, typeChecker *checker.Checker, scan *mongoCountScan, fromAlias bool) bool {
	value := skipOuterExpressions(expression)
	if ast.IsObjectLiteralExpression(value) {
		return (!fromAlias || !projected) &&
			!slices.ContainsFunc(value.Properties(), func(property *ast.Node) bool {
				return !isSafeMongoCountProperty(property, projected, typeChecker, scan)
			})
	}
	if ast.IsArrayLiteralExpression(value) {
		return (!fromAlias || !projected) &&
			!slices.ContainsFunc(value.Elements(), func(element *ast.Node) bool {
				if ast.IsSpreadElement(element) {
					return !(!projected && isSafeMongoCountValue(element.Expression(), projected, typeChecker, scan, false))
				}
				return !isSafeMongoCountValue(element, projected, typeChecker, scan, false)
			})
	}
	if ast.IsIdentifier(value) {
		if coresyntaxast.IsUnshadowedGlobal(value, "undefined", typeChecker) {
			return true
		}
		initializer := sharedmisc.ConstInitializer(value, typeChecker)
		if initializer == nil {
			return !projected
		}
		if activeDepth, active := scan.active[initializer]; active {
			scan.cycleDepth = min(scan.cycleDepth, activeDepth)
			return !projected
		}
		if completed, done := scan.results[initializer]; done {
			return completed
		}
		myDepth := len(scan.active)
		savedCycleDepth := scan.cycleDepth
		scan.cycleDepth = math.MaxInt
		scan.active[initializer] = myDepth
		safe := isSafeMongoCountValue(initializer, projected, typeChecker, scan, true)
		delete(scan.active, initializer)
		subtreeCycleDepth := scan.cycleDepth
		scan.cycleDepth = min(savedCycleDepth, subtreeCycleDepth)
		// Cache results unless this node's traversal depended on a strict ancestor in `scan.active`.
		if subtreeCycleDepth >= myDepth {
			scan.results[initializer] = safe
		}
		return safe
	}
	if !projected {
		return true
	}
	if isSafeMongoCountPrimitive(value) {
		return true
	}
	if ast.IsPrefixUnaryExpression(value) {
		return isSafeMongoCountValue(value.AsPrefixUnaryExpression().Operand, projected, typeChecker, scan, fromAlias)
	}
	return false
}

func mongoCountFilter(filter *ast.Node, projected bool, typeChecker *checker.Checker) bool {
	scan := &mongoCountScan{active: map[*ast.Node]int{}, results: map[*ast.Node]bool{}, cycleDepth: math.MaxInt}
	return isSafeMongoCountValue(filter, projected, typeChecker, scan, false)
}

func mongodbSource(call *ast.Node, access *ast.Node, context *rule.Context, countOnly bool) *model.RowSource {
	if access.Name().Text() != "toArray" || len(call.Arguments()) > 0 {
		return nil
	}
	projected := false
	current := skipOuterExpressions(access.Expression())
	for ast.IsCallExpression(current) && ast.IsPropertyAccessExpression(current.Expression()) {
		step := current.Expression()
		stepName := step.Name().Text()
		if stepName == "find" {
			if !isPackageType(context, step.Expression(), mongodbPackages, []string{"Collection"}) {
				return nil
			}
			args := current.Arguments()
			filter, options := argumentAt(args, 0), argumentAt(args, 1)
			if len(args) > 2 || (options != nil && (!countOnly || !mongoCountProjection(options))) {
				return nil
			}
			projected = projected || options != nil
			if countOnly && filter != nil && !mongoCountFilter(filter, projected, context.Checker) {
				return nil
			}
			state := &chainState{filters: []model.FilterTerm{}, projected: projected}
			if filter != nil {
				state.filters = []model.FilterTerm{filterTerm(filter, false)}
			}
			return source(model.RowLibraryMongoDB, step.Name(), state)
		}
		if stepName == "project" {
			projected = true
		} else if stepName != "sort" {
			return nil
		}
		current = skipOuterExpressions(step.Expression())
	}
	return nil
}

// `statement.all(...)` whose `prepare(sql)` is inline or a const binding; a statically bounded
// outer LIMIT or scalar aggregate already reads at most one row, and a statement whose SQL is not
// visible stays quiet.
func sqliteSource(call *ast.Node, access *ast.Node, context *rule.Context) *model.RowSource {
	if access.Name().Text() != "all" || !isPackageType(context, access.Expression(), sqlitePackages, []string{"Statement"}) {
		return nil
	}
	receiver := skipOuterExpressions(access.Expression())
	statement := receiver
	if ast.IsIdentifier(receiver) {
		statement = sharedmisc.ConstInitializer(receiver, context.Checker)
	}
	sqlText, sqlOk := "", false
	if statement != nil && ast.IsCallExpression(statement) && ast.IsPropertyAccessExpression(statement.Expression()) {
		sqlText, sqlOk = literalText(argumentAt(statement.Arguments(), 0))
	}
	if !sqlOk || !sqltokens.SqliteSelectMayReadMultipleRows(sqlText) {
		return nil
	}
	return source(model.RowLibraryBetterSqlite3, access.Name(), nil)
}

// RowSource is rowSource of row-sources.ts; call is a CallExpression node.
// It returns nil where the TypeScript returns undefined.
func RowSource(call *ast.Node, context *rule.Context, countOnly bool) *model.RowSource {
	typeChecker := context.Checker
	access := call.Expression()
	if !ast.IsPropertyAccessExpression(access) {
		if ast.IsIdentifier(access) {
			return knexSource(call, context)
		}
		return nil
	}
	if found := typeormSource(call, access, typeChecker); found != nil {
		return found
	}
	if found := sequelizeSource(call, access, typeChecker); found != nil {
		return found
	}
	if found := mikroOrmSource(call, access, typeChecker); found != nil {
		return found
	}
	if found := mongooseSource(call, typeChecker); found != nil {
		return found
	}
	if found := kyselySource(call, access, typeChecker); found != nil {
		return found
	}
	if found := mongodbSource(call, access, context, countOnly); found != nil {
		return found
	}
	if found := sqliteSource(call, access, context); found != nil {
		return found
	}
	if found := drizzleSource(call, context); found != nil {
		return found
	}
	if found := knexSource(call, context); found != nil {
		return found
	}
	return objectionSource(call, context)
}
