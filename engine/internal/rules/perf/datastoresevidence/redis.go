// Port of lib/performance/datastores/redis.ts.
package datastoresevidence

import (
	"slices"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/ormorm"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfanalysis"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/queryloopsquery"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestnode"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

type redisFlavourName string

const (
	ioredis   redisFlavourName = "ioredis"
	nodeRedis redisFlavourName = "node-redis"
)

// Batch form per command as [ioredis, node-redis]; an empty pair means only a pipeline helps.
func perKeyCommands(method string) ([2]string, bool) {
	switch method {
	case "get":
		return [2]string{"mget(keys)", "mGet(keys)"}, true
	case "set":
		return [2]string{"mset(entries)", "mSet(entries)"}, true
	case "hget":
		return [2]string{"hmget(key, fields)", "hmGet(key, fields)"}, true
	case "hgetall", "incr", "expire":
		return [2]string{}, true
	case "hset":
		return [2]string{"hset(key, fieldValues)", "hSet(key, fieldValues)"}, true
	case "del":
		return [2]string{"del(...keys)", "del(keys)"}, true
	case "exists":
		return [2]string{"exists(...keys)", "exists(keys)"}, true
	case "sadd":
		return [2]string{"sadd(key, ...members)", "sAdd(key, members)"}, true
	case "sismember":
		return [2]string{"smismember(key, members)", "smIsMember(key, members)"}, true
	case "zadd":
		return [2]string{"zadd(key, ...scoreMembers)", "zAdd(key, members)"}, true
	case "zscore":
		return [2]string{"zmscore(key, members)", "zmScore(key, members)"}, true
	case "lpush":
		return [2]string{"lpush(key, ...values)", "lPush(key, values)"}, true
	case "rpush":
		return [2]string{"rpush(key, ...values)", "rPush(key, values)"}, true
	}
	return [2]string{}, false
}

// Their batch form takes many fields or members of one key, so it fits only when every item uses
// the same key.
func singleKeyBatchCommands(method string) bool {
	switch method {
	case "hget", "hset", "sadd", "sismember", "zadd", "zscore", "lpush", "rpush":
		return true
	}
	return false
}

func isDeclaredIn(symbol *ast.Symbol, packages []string) bool {
	if symbol == nil {
		return false
	}
	for _, declaration := range symbol.Declarations {
		if _, ok := requestnode.DeclaringPackageFolder(declaration, packages); ok {
			return true
		}
	}
	return false
}

// Returns 'ioredis' or 'node-redis' for a client receiver, empty for pipelines and other types.
func redisFlavour(fileSystem vfs.FS, receiver *ast.Node, typeChecker *checker.Checker) redisFlavourName {
	symbols := requestnode.CandidateSymbols(typeChecker.GetTypeAtLocation(receiver))
	for _, symbol := range symbols {
		if isDeclaredIn(symbol, requestnode.IOREDIS_PACKAGES) {
			return ioredis
		}
	}
	for _, symbol := range symbols {
		if isDeclaredIn(symbol, requestnode.NODE_REDIS_PACKAGES) {
			return nodeRedis
		}
	}
	imported := perfanalysis.ImportedClient(fileSystem, receiver, typeChecker)
	if imported != nil && imported.PackageName != "" {
		if slices.Contains(requestnode.IOREDIS_PACKAGES, imported.PackageName) {
			return ioredis
		}
		if slices.Contains(requestnode.NODE_REDIS_PACKAGES, imported.PackageName) {
			return nodeRedis
		}
	}
	return ""
}

func queueAdvice(label string, flavour redisFlavourName) string {
	if flavour == ioredis {
		return "queue the commands on `" + label + ".pipeline()` and `exec()` once"
	}
	return "queue the commands on `" + label + ".multi()` and `execAsPipeline()` once"
}

// True when an identifier in `expression` is declared inside the loop or callback, such as the
// item itself or a key built from it.
func readsLoopScope(expression *ast.Node, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	if ast.IsIdentifier(expression) {
		symbol := typeChecker.GetSymbolAtLocation(expression)
		if symbol == nil {
			return false
		}
		for _, declaration := range symbol.Declarations {
			if ast.GetSourceFileOfNode(declaration) == ast.GetSourceFileOfNode(owner) &&
				owner.Pos() <= declaration.Pos() && declaration.End() <= owner.End() {
				return true
			}
		}
		return false
	}
	return tsx.ForEachChildUntil(expression, func(child *ast.Node) bool {
		return readsLoopScope(child, owner, typeChecker)
	})
}

// A per-key command's key may change per item; then only a pipeline sends the calls together.
// MSET takes only key/value pairs, so a SET with options such as EX or NX fits only a pipeline.
func batchFits(call *ast.Node, method string, owner model.RepeatOwner, typeChecker *checker.Checker) bool {
	method = jskit.ToLowerCase(method)
	arguments := tsx.Arguments(call)
	if method == "set" {
		return len(arguments) == 2
	}
	if !singleKeyBatchCommands(method) {
		return true
	}
	return len(arguments) > 0 && owner != nil && !readsLoopScope(tsx.Unreparse(arguments[0]), owner, typeChecker)
}

func redisMessage(label, method string, flavour redisFlavourName, batchFitsCall bool) string {
	var batch string
	if batchFitsCall {
		forms, _ := perKeyCommands(jskit.ToLowerCase(method))
		if flavour == ioredis {
			batch = forms[0]
		} else {
			batch = forms[1]
		}
	}
	queue := queueAdvice(label, flavour)
	fix := "Q" + queue[1:]
	if batch != "" {
		fix = "Batch them with `" + label + "." + batch + "`, or " + queue
	}
	return "`" + label + "." + method + "` runs once per item, one network round trip each. " + fix + ". Ignore if each command depends on the previous reply."
}

func multiKeyCommands(method string) bool {
	return method == "del" || method == "unlink" || method == "exists"
}

func scanCommands(method string) bool {
	return method == "scan" || method == "sscan" || method == "hscan" || method == "zscan"
}

// del(...keys) and exists([keys]) already send every key in one command.
func isAlreadyBatched(callee, call *ast.Node) bool {
	if !multiKeyCommands(jskit.ToLowerCase(callee.Name().Text())) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		argument = tsx.Unreparse(argument)
		if ast.IsSpreadElement(argument) || ast.IsArrayLiteralExpression(ast.SkipOuterExpressions(argument, ast.OEKAll)) {
			return true
		}
	}
	return false
}

func isBatchLengthCheck(condition *ast.Node, name string) bool {
	check := ast.SkipOuterExpressions(condition, ast.OEKAll)
	if !ast.IsBinaryExpression(check) {
		return false
	}
	binary := check.AsBinaryExpression()
	switch binary.OperatorToken.Kind {
	case ast.KindEqualsEqualsEqualsToken, ast.KindEqualsEqualsToken, ast.KindGreaterThanEqualsToken, ast.KindGreaterThanToken:
		left := tsx.Unreparse(binary.Left)
		if ast.IsPropertyAccessExpression(left) && left.Name().Text() == "length" {
			receiver := tsx.Unreparse(left.Expression())
			return ast.IsIdentifier(receiver) && receiver.Text() == name
		}
	}
	return false
}

func appendsTo(node *ast.Node, name string) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsCallExpression(node) {
		callee := tsx.Unreparse(node.Expression())
		if ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "push" {
			receiver := tsx.Unreparse(callee.Expression())
			if ast.IsIdentifier(receiver) && receiver.Text() == name {
				return true
			}
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return appendsTo(child, name) })
}

// `if (keys.length === BATCH) await del(keys)` in a loop that fills `keys` sends one batch per
// round, the advised pattern for deleting many keys.
func isFlushedBatch(callee, call *ast.Node, owner model.RepeatOwner) bool {
	if !multiKeyCommands(jskit.ToLowerCase(callee.Name().Text())) || owner == nil || ast.IsFunctionLike(owner) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		batch := ast.SkipOuterExpressions(tsx.Unreparse(argument), ast.OEKAll)
		if !ast.IsIdentifier(batch) || !appendsTo(owner.Statement(), batch.Text()) {
			continue
		}
		for node := tsx.Parent(call); node != nil && node != owner; node = tsx.Parent(node) {
			if ast.IsIfStatement(node) && isBatchLengthCheck(tsx.Unreparse(node.Expression()), batch.Text()) {
				return true
			}
		}
	}
	return false
}

func callsScan(node *ast.Node) bool {
	if ast.IsFunctionLike(node) {
		return false
	}
	if ast.IsCallExpression(node) {
		callee := tsx.Unreparse(node.Expression())
		if ast.IsPropertyAccessExpression(callee) && scanCommands(jskit.ToLowerCase(callee.Name().Text())) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, callsScan)
}

// Each round of a SCAN cursor drain needs the cursor returned by the previous round.
var scanCursorLoops = rule.NewKey[map[*ast.Node]bool]("R-perf-datastores-evidence.scanCursorLoops")

func isScanCursorLoop(owner model.RepeatOwner, context *rule.Context) bool {
	if owner == nil || ast.IsFunctionLike(owner) {
		return false
	}
	cache := scanCursorLoops.InFile(context, func() map[*ast.Node]bool { return make(map[*ast.Node]bool) })
	statement := owner.Statement()
	result, known := cache[statement]
	if !known {
		result = callsScan(statement)
		cache[statement] = result
	}
	return result
}

func counterCommands(method string) bool {
	return method == "incr" || method == "incrby" || method == "hincrby"
}

func expireCommands(method string) bool {
	return method == "expire" || method == "pexpire" || method == "expireat" || method == "pexpireat"
}

func sourceText(node *ast.Node) string {
	return tsx.Text(ast.GetSourceFileOfNode(node), node)
}

func findExpireInSubtree(node *ast.Node, minPos int, receiverText, keyText string) *ast.Node {
	if ast.IsFunctionLike(node) {
		return nil
	}
	if node.Pos() >= minPos && ast.IsCallExpression(node) {
		callee := tsx.Unreparse(node.Expression())
		arguments := tsx.Arguments(node)
		if ast.IsPropertyAccessExpression(callee) && expireCommands(jskit.ToLowerCase(callee.Name().Text())) &&
			len(arguments) > 0 &&
			sourceText(ast.SkipOuterExpressions(tsx.Unreparse(callee.Expression()), ast.OEKAll)) == receiverText &&
			sourceText(ast.SkipOuterExpressions(tsx.Unreparse(arguments[0]), ast.OEKAll)) == keyText {
			return callee
		}
	}
	if ast.IsBlock(node) || ast.IsCaseClause(node) || ast.IsDefaultClause(node) {
		// Statements after an unconditional exit never run, so an expiry there is not a real match.
		for _, statement := range tsx.Statements(node) {
			if match := findExpireInSubtree(statement, minPos, receiverText, keyText); match != nil {
				return match
			}
			if unconditionalExit(statement) {
				return nil
			}
		}
		return nil
	}
	var found *ast.Node
	tsx.ForEachChild(node, func(child *ast.Node) {
		if found == nil {
			found = findExpireInSubtree(child, minPos, receiverText, keyText)
		}
	})
	return found
}

func unconditionalExit(statement *ast.Node) bool {
	switch statement.Kind {
	case ast.KindReturnStatement, ast.KindThrowStatement, ast.KindBreakStatement, ast.KindContinueStatement:
		return true
	case ast.KindBlock:
		for _, child := range tsx.Statements(statement) {
			if unconditionalExit(child) {
				return true
			}
		}
	case ast.KindIfStatement:
		branch := statement.AsIfStatement()
		return branch.ElseStatement != nil && unconditionalExit(branch.ThenStatement) && unconditionalExit(branch.ElseStatement)
	case ast.KindLabeledStatement:
		return unconditionalExit(statement.Statement())
	}
	return false
}

// What follows `statements[startIndex]` in one statement list: the first `expire`-family call, and
// whether a statement always leaves the path before the list ends.
func expireAfterStatement(statements []*ast.Node, startIndex, counterEnd int, receiverText, keyText string) (match *ast.Node, exited bool) {
	if unconditionalExit(statements[startIndex]) {
		return nil, true
	}
	for _, statement := range statements[startIndex+1:] {
		if match := findExpireInSubtree(statement, counterEnd, receiverText, keyText); match != nil {
			return match, false
		}
		if unconditionalExit(statement) {
			return nil, true
		}
	}
	return nil, false
}

// The first `expire`-family call reachable after `counter` on the same execution path, on the same
// client and key.
func followingExpire(counter *ast.Node, receiverText, keyText string) *ast.Node {
	for child, parent := counter, tsx.Parent(counter); parent != nil; child, parent = parent, tsx.Parent(parent) {
		if ast.IsFunctionLike(parent) {
			break
		}
		switch parent.Kind {
		case ast.KindBlock, ast.KindSourceFile, ast.KindCaseClause, ast.KindDefaultClause:
			statements := tsx.Statements(parent)
			startIndex := slices.IndexFunc(statements, func(statement *ast.Node) bool {
				return statement == child || (statement.Pos() <= child.Pos() && child.End() <= statement.End())
			})
			if startIndex < 0 {
				continue
			}
			match, exited := expireAfterStatement(statements, startIndex, counter.End(), receiverText, keyText)
			if match != nil {
				return match
			}
			if exited {
				return nil
			}
			continue
		case ast.KindIfStatement, ast.KindConditionalExpression, ast.KindSwitchStatement, ast.KindCaseBlock:
			continue
		}
		var found *ast.Node
		tsx.ForEachChild(parent, func(sibling *ast.Node) {
			if found == nil && sibling != child && sibling.Pos() >= child.End() {
				found = findExpireInSubtree(sibling, counter.End(), receiverText, keyText)
			}
		})
		if found != nil {
			return found
		}
	}
	return nil
}

func incrThenExpireMessage(label, counterMethod, expireMethod string) string {
	counter := label + "." + counterMethod
	expire := label + "." + expireMethod
	atomic := label + ".multi()." + counterMethod + "(key)." + expireMethod + "(key, ttl, 'NX').exec()"
	return "`" + counter + "` and the later `" + expire + "` on the same key are two round trips and not atomic: if the process stops or the second command fails in between, the key keeps its count with no TTL and never resets. Send both in one `" + atomic + "` (`NX` needs Redis 7 and keeps the TTL of the first increment), or run both in one Lua script. Caveat: the counter value then comes from the `exec()` reply."
}

func checkIncrThenExpire(node, callee *ast.Node, context *rule.Context) {
	if !counterCommands(jskit.ToLowerCase(callee.Name().Text())) {
		return
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return
	}
	receiver := tsx.Unreparse(callee.Expression())
	expire := followingExpire(node, sourceText(ast.SkipOuterExpressions(receiver, ast.OEKAll)), sourceText(ast.SkipOuterExpressions(tsx.Unreparse(arguments[0]), ast.OEKAll)))
	if expire == nil || redisFlavour(context.FS(), receiver, context.Checker) == "" {
		return
	}
	context.Report(callee.Name(), "redis-incr-then-expire",
		incrThenExpireMessage(requestnode.ReceiverLabel(receiver), callee.Name().Text(), expire.Name().Text()), "", nil)
}

// CheckRedisCall is checkRedisCall.
func CheckRedisCall(context *rule.Context, node *ast.Node) {
	callee := tsx.Unreparse(node.Expression())
	if !ast.IsPropertyAccessExpression(callee) {
		return
	}
	checkIncrThenExpire(node, callee, context)
	method := jskit.ToLowerCase(callee.Name().Text())
	if _, known := perKeyCommands(method); !known {
		return
	}
	if !collections.IsRepeated(node, context.Checker) {
		return
	}
	owner := collections.FindRepeatOwner(node, context.Checker)
	if ormorm.IsSequentialByDesign(node, owner) || isScanCursorLoop(owner, context) ||
		isAlreadyBatched(callee, node) || isFlushedBatch(callee, node, owner) {
		return
	}
	receiver := tsx.Unreparse(callee.Expression())
	flavour := redisFlavour(context.FS(), receiver, context.Checker)
	if flavour == "" || owner == nil || !queryloopsquery.ShouldReportLoopQuery(node, context.Checker, model.LoopQueryOptions{Owner: owner}) {
		return
	}
	arguments := tsx.Arguments(node)
	if flavour != ioredis && multiKeyCommands(method) && len(arguments) == 1 &&
		queryloopsquery.IsBatchCollection(tsx.Unreparse(arguments[0]), owner, context.Checker, 0) {
		return
	}
	context.Report(callee.Name(), "redis-command-in-loop",
		redisMessage(requestnode.ReceiverLabel(receiver), callee.Name().Text(), flavour, batchFits(node, callee.Name().Text(), owner, context.Checker)), "", nil)
}
