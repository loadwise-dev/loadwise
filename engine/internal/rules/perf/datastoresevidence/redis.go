package datastoresevidence

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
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

// A literal [key] still costs one round trip per key, even when spread.
func isAlreadyBatched(call *ast.Node) bool {
	for _, argument := range tsx.Arguments(call) {
		value := ast.SkipOuterExpressions(tsx.Unreparse(argument), ast.OEKAll)
		if ast.IsSpreadElement(value) {
			value = ast.SkipOuterExpressions(tsx.Unreparse(value.Expression()), ast.OEKAll)
			if !ast.IsArrayLiteralExpression(value) {
				return true
			}
		}
		if ast.IsArrayLiteralExpression(value) {
			elements := value.AsArrayLiteralExpression().Elements.Nodes
			if len(elements) != 1 || ast.IsSpreadElement(elements[0]) {
				return true
			}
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
		if property, ok := coresyntaxast.StaticMemberName(left); ok && property == "length" {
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
		if method, ok := coresyntaxast.StaticMemberName(callee); ok && method == "push" {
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
func isFlushedBatch(call *ast.Node, owner model.RepeatOwner) bool {
	if owner == nil || ast.IsFunctionLike(owner) {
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

type scanClient struct {
	binding *ast.Symbol
	path    string
}

func scanClientOf(receiver *ast.Node, typeChecker *checker.Checker) scanClient {
	value := ast.SkipOuterExpressions(tsx.Unreparse(receiver), ast.OEKAll)
	if ast.IsIdentifier(value) && typeChecker != nil {
		return scanClient{binding: typeChecker.GetSymbolAtLocation(value), path: value.Text()}
	}
	return scanClient{path: sourceText(value)}
}

func scanClients(statement *ast.Node, typeChecker *checker.Checker) map[scanClient]bool {
	var clients map[scanClient]bool
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsFunctionLike(node) || coresyntaxast.IsLoopStatement(node) {
			return
		}
		if ast.IsCallExpression(node) {
			callee := tsx.Unreparse(node.Expression())
			method := redisMethodName(callee)
			if method != nil && scanCommands(jskit.ToLowerCase(method.Text())) {
				if clients == nil {
					clients = make(map[scanClient]bool)
				}
				clients[scanClientOf(callee.Expression(), typeChecker)] = true
			}
		}
		tsx.ForEachChild(node, visit)
	}
	visit(statement)
	return clients
}

// Cache even loops with no SCAN. Only the client draining the cursor gets the exemption.
var scanCursorLoops = rule.NewKey[map[*ast.Node]map[scanClient]bool]("R-perf-datastores-evidence.scanCursorLoops")

func isScanCursorLoop(owner model.RepeatOwner, receiver *ast.Node, context *rule.Context) bool {
	if owner == nil || ast.IsFunctionLike(owner) {
		return false
	}
	cache := scanCursorLoops.InFile(context, func() map[*ast.Node]map[scanClient]bool {
		return make(map[*ast.Node]map[scanClient]bool)
	})
	statement := owner.Statement()
	result, known := cache[statement]
	if !known {
		result = scanClients(statement, context.Checker)
		cache[statement] = result
	}
	return len(result) > 0 && result[scanClientOf(receiver, context.Checker)]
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

type redisCounter struct {
	receiver, key *ast.Node
	checker       *checker.Checker
}

// Identical source text can refer to a different binding in a nested block,
// including inside a member access, computed key or template string.
func (counter redisCounter) matches(operand, candidate *ast.Node) bool {
	candidate = ast.SkipOuterExpressions(tsx.Unreparse(candidate), ast.OEKAll)
	if operand.Kind != candidate.Kind || sourceText(operand) != sourceText(candidate) {
		return false
	}
	if counter.checker == nil || ast.IsStringLiteralLike(operand) {
		return true
	}
	if ast.IsIdentifier(operand) {
		return counter.checker.GetSymbolAtLocation(operand) == counter.checker.GetSymbolAtLocation(candidate)
	}
	return slices.Equal(counter.bindings(operand), counter.bindings(candidate))
}

func (counter redisCounter) bindings(expression *ast.Node) []*ast.Symbol {
	var bindings []*ast.Symbol
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsIdentifier(node) && !sharedmisc.IsPropertyNamePosition(node) {
			bindings = append(bindings, sharedmisc.SymbolOf(node, counter.checker))
		}
		tsx.ForEachChild(node, visit)
	}
	visit(expression)
	return bindings
}

func findExpireInSubtree(node *ast.Node, minPos int, counter redisCounter) *ast.Node {
	if ast.IsFunctionLike(node) {
		return nil
	}
	if node.Pos() >= minPos && ast.IsCallExpression(node) {
		callee := tsx.Unreparse(node.Expression())
		method := redisMethodName(callee)
		arguments := tsx.Arguments(node)
		if method != nil && expireCommands(jskit.ToLowerCase(method.Text())) &&
			len(arguments) > 0 &&
			counter.matches(counter.receiver, callee.Expression()) && counter.matches(counter.key, arguments[0]) {
			return method
		}
	}
	if ast.IsBlock(node) || ast.IsCaseClause(node) || ast.IsDefaultClause(node) {
		// Statements after an unconditional exit never run, so an expiry there is not a real match.
		for _, statement := range tsx.Statements(node) {
			if match := findExpireInSubtree(statement, minPos, counter); match != nil {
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
			found = findExpireInSubtree(child, minPos, counter)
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
func expireAfterStatement(statements []*ast.Node, startIndex, counterEnd int, target redisCounter) (match *ast.Node, exited bool) {
	if unconditionalExit(statements[startIndex]) {
		return nil, true
	}
	for _, statement := range statements[startIndex+1:] {
		if match := findExpireInSubtree(statement, counterEnd, target); match != nil {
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
func followingExpire(counter *ast.Node, typeChecker *checker.Checker) *ast.Node {
	receiver := tsx.Unreparse(counter.Expression()).Expression()
	target := redisCounter{
		receiver: ast.SkipOuterExpressions(tsx.Unreparse(receiver), ast.OEKAll),
		key:      ast.SkipOuterExpressions(tsx.Unreparse(tsx.Arguments(counter)[0]), ast.OEKAll),
		checker:  typeChecker,
	}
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
			match, exited := expireAfterStatement(statements, startIndex, counter.End(), target)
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
				found = findExpireInSubtree(sibling, counter.End(), target)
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

func checkIncrThenExpire(node, callee, name *ast.Node, context *rule.Context) {
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return
	}
	receiver := tsx.Unreparse(callee.Expression())
	expire := followingExpire(node, context.Checker)
	if expire == nil || redisFlavour(context.FS(), receiver, context.Checker) == "" {
		return
	}
	context.Report(name, "redis-incr-then-expire",
		incrThenExpireMessage(requestnode.ReceiverLabel(receiver), name.Text(), expire.Text()), "", nil)
}

// CheckRedisCall is checkRedisCall.
func CheckRedisCall(context *rule.Context, node *ast.Node) {
	callee := tsx.Unreparse(node.Expression())
	name := redisMethodName(callee)
	if name == nil {
		return
	}
	method := jskit.ToLowerCase(name.Text())
	if counterCommands(method) {
		checkIncrThenExpire(node, callee, name, context)
	}
	if _, known := perKeyCommands(method); !known {
		return
	}
	if !collections.IsRepeated(node, context.Checker) {
		return
	}
	owner := collections.FindRepeatOwner(node, context.Checker)
	receiver := tsx.Unreparse(callee.Expression())
	if ormorm.IsSequentialByDesign(node, owner) || isScanCursorLoop(owner, receiver, context) {
		return
	}
	multiKey := multiKeyCommands(method)
	if multiKey && (isAlreadyBatched(node) || isFlushedBatch(node, owner)) {
		return
	}
	flavour := redisFlavour(context.FS(), receiver, context.Checker)
	if flavour == "" || owner == nil || !queryloopsquery.ShouldReportLoopQuery(node, context.Checker, model.LoopQueryOptions{Owner: owner}) {
		return
	}
	arguments := tsx.Arguments(node)
	if flavour != ioredis && multiKey && len(arguments) == 1 &&
		queryloopsquery.IsBatchCollection(tsx.Unreparse(arguments[0]), owner, context.Checker, 0) {
		return
	}
	context.Report(name, "redis-command-in-loop",
		redisMessage(requestnode.ReceiverLabel(receiver), name.Text(), flavour, batchFits(node, name.Text(), owner, context.Checker)), "", nil)
}
