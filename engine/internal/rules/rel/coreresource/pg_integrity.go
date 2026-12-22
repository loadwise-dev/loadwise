// Port of lib/performance/datastores/pg-integrity.ts.
package coreresource

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// poolTypes of pg-integrity.ts (mysql-session.ts declares its own `poolTypes`).
var pgIntegrityPoolTypes = []string{"Pool"}

// QueryTypes is `queryTypes` of pg-integrity.ts; treat as read-only.
var QueryTypes = []string{"Pool", "Client", "ClientBase", "PoolClient"}

const transactionMode = `(?:isolation level (?:serializable|repeatable read|read (?:un)?committed)|read (?:write|only)|(?:not )?deferrable)`
const transactionModes = transactionMode + `(?:(?:,| )` + transactionMode + `)*`

var transactionStart = jsre.MustCompile(`^(?:begin(?: work| transaction)?|start transaction)(?: `+transactionModes+`)?$`, "i")
var setTransaction = jsre.MustCompile(`^set transaction `+transactionModes+`$`, "i")
var transactionEnd = jsre.MustCompile(`^(?:end|abort|commit|rollback)(?: work| transaction)?(?: and (?:no )?chain)?$`, "i")
var savepoint = jsre.MustCompile(`^(?:savepoint|release(?: savepoint)?|rollback(?: work| transaction)? to(?: savepoint)?) [a-z_][a-z0-9_$]*$`, "i")

// Even a SELECT can change session state through a function. Only rewrite a
// fixed scalar projection with no table, function, or additional statement.
var independentSelect = jsre.MustCompile(`^select\s+(?:[0-9]+|\$[1-9][0-9]*|null|true|false)\s*;?$`, "i")

func IsSessionIndependentCheckoutQuery(call *ast.Node) bool {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	argument := tsx.Unreparse(arguments[0])
	return ast.IsStringLiteralLike(argument) && independentSelect.Test(jskit.Trim(argument.Text()))
}

var normalizedComments = jsre.MustCompile(`--[^\r\n]*|\/\*[\s\S]*?\*\/`, "g")
var normalizedWhitespace = jsre.MustCompile(`\s+`, "g")
var normalizedCommas = jsre.MustCompile(` ?, ?`, "g")

func normalizeStatement(text string) string {
	withoutComments := normalizedComments.ReplaceClosable(text, func(*jsre.Match) string { return " " }, jsre.BlockComment('_'))
	// `.replace(/;$/, '')` drops one trailing semicolon.
	statement := jskit.TrimEnd(strings.TrimSuffix(jskit.Trim(withoutComments), ";"))
	statement = normalizedWhitespace.Replace(statement, func(match *jsre.Match) string { return " " })
	return normalizedCommas.Replace(statement, func(match *jsre.Match) string { return "," })
}

var quoteCharacter = jsre.MustCompile(`['"]`, "")
var commentStart = jsre.MustCompile(`--|\/\*`, "")
var chainedEnd = jsre.MustCompile(` and chain$`, "i")
var rollbackStart = jsre.MustCompile(`^(?:rollback|abort)\b`, "i")
var startsWithLetter = jsre.MustCompile(`^[a-z]`, "i")
var transactionKeyword = jsre.MustCompile(`^(?:begin|start|set transaction|end|abort|commit|rollback|release|savepoint|prepare transaction)\b`, "i")

// Only simple boundaries can be wrapped in one checkout. A chained transaction
// remains open, and a savepoint rollback leaves the enclosing transaction active. "" is the TS undefined; the TS
// exports this function for the site fixes, which stay in Node.
func poolTransactionBoundary(text string) string {
	if quoteCharacter.Test(text) && commentStart.Test(text) {
		return "ambiguous"
	}
	statement := normalizeStatement(text)
	if transactionStart.Test(statement) {
		return "begin"
	}
	if transactionEnd.Test(statement) && !chainedEnd.Test(statement) {
		if rollbackStart.Test(statement) {
			return "rollback"
		}
		return "commit"
	}
	if setTransaction.Test(statement) {
		return ""
	}
	if strings.Contains(statement, ";") || !startsWithLetter.Test(statement) || transactionKeyword.Test(statement) {
		return "ambiguous"
	}
	return ""
}

var transactionControlStart = jsre.MustCompile(`^\s*(?:begin\b|start\b|set\b|end\b|abort\b|commit\b|rollback\b|release\b|savepoint\b|--|\/\*)`, "i")

// transactionControl of pg-integrity.ts (mysql-session.ts declares its own `transactionControl`).
func pgIntegrityTransactionControl(text string) bool {
	// Restrict recognition to one command. A complete transaction submitted in
	// one query uses one connection, and COMMIT PREPARED can use another session.
	if !transactionControlStart.Test(text) {
		return false
	}
	if quoteCharacter.Test(text) {
		return false
	}
	statement := normalizeStatement(text)
	return transactionStart.Test(statement) ||
		transactionEnd.Test(statement) ||
		savepoint.Test(statement) ||
		setTransaction.Test(statement)
}

// The name a property is written with; a computed name counts only when it is a string or number
// literal. The second result is false where the TS returns undefined.
func propertyNameText(name *ast.Node) (string, bool) {
	if !ast.IsComputedPropertyName(name) {
		return name.Text(), true
	}
	key := sharedmisc.UnwrapExpression(tsx.Unreparse(name.Expression()))
	if ast.IsStringLiteralLike(key) || ast.IsNumericLiteral(key) {
		return key.Text(), true
	}
	return "", false
}

// TextArgument returns nil where the TS returns undefined.
func TextArgument(argument *ast.Node) *ast.Node {
	options := sharedmisc.UnwrapExpression(argument)
	if !ast.IsObjectLiteralExpression(options) {
		return options
	}

	var text *ast.Node
	for _, property := range options.Properties() {
		if !ast.IsPropertyAssignment(property) && !ast.IsShorthandPropertyAssignment(property) {
			return nil
		}
		name, ok := propertyNameText(property.Name())
		if !ok {
			return nil
		}
		// pg delegates to config.submit when it is callable. An unknown spread
		// anywhere, or a custom prototype, can supply that separate contract.
		if name == "submit" || name == "__proto__" {
			return nil
		}
		if name == "text" {
			if ast.IsPropertyAssignment(property) {
				text = sharedmisc.UnwrapExpression(tsx.Unreparse(property.Initializer()))
			} else {
				text = property.Name()
			}
		}
	}
	return text
}

func UsesDriverQuery(call *ast.Node, receiver *ast.Node, types []string, context *rule.Context) bool {
	if !isPackageType(context, receiver, requestnode.PG_PACKAGES, types) {
		return false
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	declaration := signature.Declaration()
	declaringType := tsx.Parent(declaration)
	declaringName := ""
	hasDeclaringName := false
	if (ast.IsClassLike(declaringType) || ast.IsInterfaceDeclaration(declaringType)) && declaringType.Name() != nil {
		declaringName, hasDeclaringName = declaringType.Name().Text(), true
	}
	if !hasDeclaringName || !slices.Contains(QueryTypes, declaringName) {
		return false
	}
	_, declared := requestnode.DeclaringPackageFolder(declaration, requestnode.PG_PACKAGES)
	return declared
}

// QueryMethod returns the `query` name node (identifier or string literal) of `client.query(...)`, or nil.
func QueryMethod(call *ast.Node) *ast.Node {
	access := tsx.Unreparse(call.Expression())
	var method *ast.Node
	if ast.IsPropertyAccessExpression(access) {
		method = access.Name()
	} else if ast.IsElementAccessExpression(access) && ast.IsStringLiteralLike(tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)) {
		method = tsx.Unreparse(access.AsElementAccessExpression().ArgumentExpression)
	}
	if method != nil && method.Text() == "query" && len(tsx.Arguments(call)) > 0 {
		return method
	}
	return nil
}

// querySql: the second result is false where the TS returns undefined.
func querySql(call *ast.Node, receiver *ast.Node, context *rule.Context) (string, bool) {
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return "", false
	}
	query := TextArgument(tsx.Unreparse(arguments[0]))
	if query == nil {
		return "", false
	}
	if ast.IsStringLiteralLike(query) {
		return query.Text(), true
	}
	concatenation := ast.IsBinaryExpression(query) && query.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken
	assembled := ast.IsTemplateExpression(query) || concatenation
	if !assembled && !ast.IsIdentifier(query) {
		return "", false
	}
	if assembled && !UsesDriverQuery(call, receiver, QueryTypes, context) {
		return "", false
	}
	if concatenation && context.Checker.GetTypeAtLocation(query).Flags()&checker.TypeFlagsStringLike == 0 {
		return "", false
	}
	fragment := requestnode.AnalyzeFragment(query, context.Checker)
	if fragment == nil || fragment.WithoutText {
		return "", false
	}
	return fragment.Text, true
}

type sessionEffectsSource string

const (
	sessionEffectsFromPool    sessionEffectsSource = "pool"
	sessionEffectsFromRelease sessionEffectsSource = "release"
)

func reportEffects(effects *requestnode.SessionEffects, node *ast.Node, context *rule.Context, source sessionEffectsSource) {
	pool := source == sessionEffectsFromPool
	if effects.AdvisoryLocks.Len() > 0 {
		problem := "This release can return the connection to the pool with a session advisory lock still held."
		if pool {
			problem = "This query can acquire a session advisory lock and return its connection to the pool."
		}
		context.Report(
			node,
			"pg-advisory-lock-session",
			problem+" Keep the same checked-out client throughout the protected work and unlock on that client before release. Discard the connection if cleanup fails.",
			"", nil,
		)
	}
	if effects.Subscriptions.Len() > 0 {
		problem := "This release can return a PostgreSQL connection that is still subscribed to notifications."
		if pool {
			problem = "LISTEN subscribes the connection used by this query, but pool.query() returns that connection to the pool."
		}
		context.Report(
			node,
			"pg-listen-session",
			problem+" Keep one checked-out client for the listener’s lifetime and unsubscribe on that client before release. Discard the connection if cleanup fails.",
			"", nil,
		)
	}
}

func checkSessionRelease(call *ast.Node, receiver *ast.Node, context *rule.Context) {
	if !ast.IsIdentifier(receiver) || !UsesDriverQuery(call, receiver, QueryTypes, context) {
		return
	}
	effects := requestnode.EffectsAtOrdinaryRelease(call, receiver, requestnode.SessionReleaseContext{
		Context: context,
		IsCheckout: func(checkout *ast.Node, pool *ast.Node) bool {
			return UsesDriverQuery(checkout, pool, pgIntegrityPoolTypes, context)
		},
		IsClientQuery: func(query *ast.Node, client *ast.Node) bool {
			return UsesDriverQuery(query, client, QueryTypes, context)
		},
		QueryText: func(query *ast.Node) (string, bool) { return querySql(query, receiver, context) },
	})
	if effects != nil {
		reportEffects(effects, tsx.Unreparse(call.Expression()), context, sessionEffectsFromRelease)
	}
}

func CheckPgIntegrity(call *ast.Node, context *rule.Context) {
	checkMysqlSession(call, context)
	access := tsx.Unreparse(call.Expression())
	if !ast.IsPropertyAccessExpression(access) && !ast.IsElementAccessExpression(access) {
		return
	}
	receiver := tsx.Unreparse(access.Expression())
	if member, ok := coresyntaxast.StaticMemberName(access); ok && member == "release" {
		checkSessionRelease(call, receiver, context)
	}
	method := QueryMethod(call)
	if method == nil {
		return
	}
	text, ok := querySql(call, receiver, context)
	if !ok {
		return
	}

	if pgIntegrityTransactionControl(text) && UsesDriverQuery(call, receiver, pgIntegrityPoolTypes, context) {
		context.Report(
			method,
			"pg-transaction-on-pool",
			"Each pool.query() can run on a different connection, so BEGIN and COMMIT do not share one transaction. Use `const client = await pool.connect()`, run every statement on `client`, and call `client.release()` in finally.",
			"", nil,
		)
	}
	if requestnode.SessionSqlCandidate.Test(text) && UsesDriverQuery(call, receiver, pgIntegrityPoolTypes, context) {
		effects := requestnode.NewSessionEffects()
		if requestnode.RecordSessionEffects(context.Scan.SQLParser, text, &effects) {
			reportEffects(&effects, method, context, sessionEffectsFromPool)
		}
	}
}
