// Which password writes reach the database with nothing in between that could hash the value: the MongoDB driver, a
// Prisma client without extensions and the Kysely or Drizzle query builders run no model hooks, and no code on the
// way to the write replaces the value.
package authcryptoplaintext

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// mongoWrites are names only the MongoDB driver has. Hosted backends also offer `collection(name).create()` and
// `.update()`, and hash the password on the server.
var mongoWrites = map[string]bool{"insert": true, "insertOne": true, "insertMany": true, "updateOne": true, "updateMany": true, "findOneAndUpdate": true}

var (
	hashingText = jsre.MustCompile(`hash|crypt|argon2|pbkdf2|digest|cipher`, "i")
	// `crypt($2, gen_salt('bf'))` or `SHA2(?, 256)`: the database hashes the value.
	hashingSql = jsre.MustCompile(`\b(?:\w*crypt|password|sha\d*|md5|hmac|digest|encode|\w*hash\w*)\s*\(`, "i")
	sqlFilter  = jsre.MustCompile(`\bwhere\b[\s\S]*`, "i")
	// Columns of a mail server, database or device. Its password has to be read back, so hashing is no answer.
	connectionColumn = jsre.MustCompile(`^(?:(?:\w*_)?(?:host|hostname|port)|(?:smtp|mail|db)\w*|ssid|database|connection\w*|endpoint|protocol)$`, "i")
	parsesInput      = map[string]bool{"parse": true, "parseAsync": true, "safeParse": true, "safeParseAsync": true, "validate": true, "validateAsync": true, "validateSync": true, "transform": true, "cast": true}
	copiesObject     = map[string]bool{"omit": true, "pick": true, "omitBy": true, "pickBy": true, "clone": true, "cloneDeep": true, "structuredClone": true}
)

// storesAsGiven holds when the statement writes the bound password to its column without a database function, and does
// not only look it up.
func storesAsGiven(statement string) bool {
	written := sqlFilter.Replace(statement, func(*jsre.Match) string { return "" })
	if !sqlWritesPassword.Test(written) || hashingSql.Test(written) {
		return false
	}
	return !slices.ContainsFunc(strings.FieldsFunc(written, func(character rune) bool {
		return strings.ContainsRune(" \t\r\n(),=\"`", character)
	}), connectionColumn.Test)
}

func describesConnection(literal *ast.Node) bool {
	return slices.ContainsFunc(literal.Properties(), func(property *ast.Node) bool {
		name := property.Name()
		if name == nil {
			return false
		}
		key, _ := secexposure.PropertyKeyName(name)
		return connectionColumn.Test(key)
	})
}

// hashedOnTheWay reports code between the request and the write that can replace the password: an assignment from a
// call, an earlier middleware, a schema or a decorated field that hashes.
func hashedOnTheWay(value *ast.Node, typeChecker *checker.Checker) bool {
	if typeChecker.GetTypeAtLocation(value).Flags()&(checker.TypeFlagsBooleanLike|checker.TypeFlagsNumberLike) != 0 {
		return true
	}
	if symbol := perfanalysis.ResolvedSymbol(value, typeChecker); symbol != nil {
		if field := firstDeclaration(symbol); field != nil && ast.IsPropertyDeclaration(field) && hashingText.Test(nodeText(field)) {
			return true
		}
	}
	for function := coresyntaxast.EnclosingFunction(value); function != nil; function = coresyntaxast.EnclosingFunction(function) {
		if replacesPassword(function.Body(), typeChecker) {
			return true
		}
		registration := tsx.Parent(function)
		if !ast.IsCallExpression(registration) {
			continue
		}
		for _, middleware := range tsx.Arguments(registration) {
			if !slotIs(middleware, function) && namesHashing(middleware, typeChecker) {
				return true
			}
		}
	}
	return false
}

func replacesPassword(node *ast.Node, typeChecker *checker.Checker) bool {
	if node == nil {
		return false
	}
	if ast.IsBinaryExpression(node) {
		assignment := node.AsBinaryExpression()
		if assignment.OperatorToken.Kind == ast.KindEqualsToken && isPasswordKey(lastSegmentOrEmpty(assignment.Left)) &&
			ast.IsCallExpression(secexposure.UnwrapAwaited(assignment.Right)) {
			return true
		}
	}
	if ast.IsCallExpression(node) && ast.IsPropertyAccessExpression(node.Expression()) &&
		parsesInput[node.Expression().Name().Text()] && namesHashing(node.Expression().Expression(), typeChecker) {
		return true
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return replacesPassword(child, typeChecker) })
}

// namesHashing holds when an expression, or the project code it names, mentions hashing.
func namesHashing(node *ast.Node, typeChecker *checker.Checker) bool {
	if hashingText.Test(nodeText(node)) {
		return true
	}
	target := node
	if ast.IsCallExpression(node) {
		target = node.Expression()
	}
	declaration := projectDeclaration(target, typeChecker)
	return declaration != nil && hashingText.Test(nodeText(declaration))
}

// prismaExtensions is cached because one project answers it once for every write.
var prismaExtensions = rule.NewKey[bool]("authcryptoplaintext.prismaExtensions")

func writesWithoutHooks(call *ast.Node, index int, context *model.SecurityRuleContext) bool {
	return isDriverWrite(call, context) || forwardsToQueryBuilder(call, index, context)
}

func isDriverWrite(call *ast.Node, context *model.SecurityRuleContext) bool {
	receiver := sharedmisc.UnwrapExpression(sharedmisc.UnwrapExpression(call.Expression()).Expression())
	method, _ := secexposure.MethodName(call)
	if mongoWrites[method] && isMongoCollection(receiver, context.Checker) || isQueryBuilderChain(receiver, context.File) {
		return true
	}
	return ast.IsPropertyAccessExpression(receiver) &&
		perfanalysis.PrismaClientReceiver(context.FS(), receiver.Expression(), context.Checker) &&
		!extendsPrisma(context)
}

// `db.collection('users')`, directly or through a const, is the MongoDB driver's collection.
func isMongoCollection(receiver *ast.Node, typeChecker *checker.Checker) bool {
	value := receiver
	if ast.IsIdentifier(value) {
		value = sharedmisc.UnwrapExpression(sharedmisc.ConstInitializer(value, typeChecker))
	}
	if value == nil || !ast.IsCallExpression(value) {
		return false
	}
	name, _ := secexposure.MethodName(value)
	arguments := tsx.Arguments(value)
	return name == "collection" && len(arguments) == 1 && ast.IsStringLiteralLike(arguments[0])
}

// `db.insertInto('users')` and `db.updateTable('users')` are Kysely; `db.insert(users)` and `db.update(users)` count
// in a file that imports Drizzle.
func isQueryBuilderChain(receiver *ast.Node, file *ast.SourceFile) bool {
	for current := receiver; ast.IsCallExpression(current); {
		callee := sharedmisc.UnwrapExpression(current.Expression())
		if !ast.IsPropertyAccessExpression(callee) {
			return false
		}
		switch callee.Name().Text() {
		case "insertInto", "updateTable":
			return true
		case "insert", "update":
			return secexposure.FileMentions(file, []string{"drizzle-orm"})
		}
		current = sharedmisc.UnwrapExpression(callee.Expression())
	}
	return false
}

// `repository.create({ password })` where the project's own method hands that argument to a query builder's
// `.values()` or `.set()`.
func forwardsToQueryBuilder(call *ast.Node, index int, context *model.SecurityRuleContext) bool {
	method := projectMethodOf(call, context)
	if method == nil {
		return false
	}
	parameter := parameterNameAt(method, index)
	if parameter == nil || hashingText.Test(nodeText(method.Body())) {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(parameter, method.Body(), context.Checker) {
		// The whole entity, possibly through a helper such as `omit(entity, 'ids')`.
		argument := reference
		if parent := tsx.Parent(argument); ast.IsCallExpression(parent) && len(tsx.Arguments(parent)) > 0 && slotIs(tsx.Arguments(parent)[0], argument) {
			if name, _ := secexposure.MethodName(parent); copiesObject[name] || copiesObject[lastSegmentOrEmpty(parent.Expression())] {
				argument = parent
			}
		}
		write := tsx.Parent(argument)
		if !ast.IsCallExpression(write) || !hasArgument(write, argument) {
			continue
		}
		name, _ := secexposure.MethodName(write)
		callee := sharedmisc.UnwrapExpression(write.Expression())
		if (name == "values" || name == "set") && ast.IsPropertyAccessExpression(callee) &&
			isQueryBuilderChain(sharedmisc.UnwrapExpression(callee.Expression()), ast.GetSourceFileOfNode(write)) {
			return true
		}
	}
	return false
}

// A Prisma query extension or middleware can hash the password, often in another file than the one installing it.
func extendsPrisma(context *model.SecurityRuleContext) bool {
	return prismaExtensions.InProgram(context.Program, func() bool {
		return slices.ContainsFunc(context.Program.TS.GetSourceFiles(), func(source *ast.SourceFile) bool {
			text := source.Text()
			return queryloopsguard.IsProjectSource(source) &&
				(strings.Contains(text, "$extends(") || strings.Contains(text, "$use(") || strings.Contains(text, "defineExtension("))
		})
	})
}
