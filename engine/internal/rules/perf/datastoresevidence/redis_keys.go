// KEYS walks the whole keyspace in one command.
package datastoresevidence

import (
	"math"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const unitID = "R-perf-datastores-evidence"

func init() {
	rule.Register(
		rule.Entry{
			Hook: perf.HookCall, Name: "datastores/redis#checkRedisCall", Unit: unitID,
			Rules: []string{"redis-command-in-loop", "redis-incr-then-expire"}, Node: CheckRedisCall,
		},
		rule.Entry{
			Hook: perf.HookCall, Name: "datastores/redis-keys#check", Unit: unitID,
			Rules: []string{"redis-keys-command"}, Node: Check,
		},
		rule.Entry{
			Hook: perf.HookCall, Name: "datastores/session-store#check", Unit: unitID,
			Rules: []string{sessionStoreRuleID}, Node: SessionStoreCheck,
		},
	)
}

const nodeRedisArrayIteratorMajor = 5

// The package folder (`.../node_modules/ioredis`) a symbol is declared in, when it is one of
// `packages`.
func symbolPackageFolder(symbol *ast.Symbol, packages []string) string {
	if symbol != nil {
		for _, declaration := range symbol.Declarations {
			if folder, ok := requestnode.DeclaringPackageFolder(declaration, packages); ok && folder != "" {
				return folder
			}
		}
	}
	return ""
}

func majorVersion(fileSystem vfs.FS, packageFolder string) *float64 {
	parsed, err := system.ParseJsonFile(fileSystem, packageFolder+"/package.json")
	if err != nil || parsed == nil {
		return nil
	}
	manifest, _ := parsed.(map[string]any)
	version := manifest["version"]
	// parseInt coerces its input to a string. For arrays, only the part before the first comma can count.
	for values, ok := version.([]any); ok && len(values) > 0; values, ok = version.([]any) {
		version = values[0]
	}
	text, _ := version.(string)
	if number, ok := version.(float64); ok {
		text = jskit.NumberToString(number)
	}
	major, ok := jskit.ParseInt(text, 10)
	if !ok {
		major = math.NaN()
	}
	return &major
}

type redisClientInfo struct {
	flavour redisFlavourName
	major   *float64
}

// Client flavour and major version, undefined for pipelines and other types.
func redisClient(fileSystem vfs.FS, receiver *ast.Node, typeChecker *checker.Checker) *redisClientInfo {
	symbols := requestnode.CandidateSymbols(typeChecker.GetTypeAtLocation(receiver))
	for _, symbol := range symbols {
		if symbolPackageFolder(symbol, requestnode.IOREDIS_PACKAGES) != "" {
			return &redisClientInfo{flavour: ioredis}
		}
		if folder := symbolPackageFolder(symbol, requestnode.NODE_REDIS_PACKAGES); folder != "" {
			return &redisClientInfo{flavour: nodeRedis, major: majorVersion(fileSystem, folder)}
		}
	}
	return nil
}

func isKeysCommandName(node *ast.Node) bool {
	return node != nil && ast.IsStringLiteralLike(node) && jskit.ToLowerCase(node.Text()) == "keys"
}

func redisMethodName(callee *ast.Node) *ast.Node {
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name()
	}
	if ast.IsElementAccessExpression(callee) {
		name := sharedmisc.UnwrapExpression(callee.AsElementAccessExpression().ArgumentExpression)
		if name != nil && ast.IsStringLiteralLike(name) {
			return name
		}
	}
	return nil
}

// `redis.keys(p)`, `redis.call('KEYS', p)`, `client.sendCommand(['KEYS', p])`.
func isKeysCall(call, method *ast.Node) bool {
	if method == nil {
		return false
	}
	switch jskit.ToLowerCase(method.Text()) {
	case "keys":
		return true
	case "call", "send_command", "sendcommand":
		// Raw-command entry points that take the command name as an argument.
	default:
		return false
	}
	arguments := tsx.Arguments(call)
	if len(arguments) == 0 {
		return false
	}
	first := sharedmisc.UnwrapExpression(arguments[0])
	if isKeysCommandName(first) {
		return true
	}
	if !ast.IsArrayLiteralExpression(first) {
		return false
	}
	elements := first.AsArrayLiteralExpression().Elements.Nodes
	return len(elements) > 0 && isKeysCommandName(sharedmisc.UnwrapExpression(elements[0]))
}

const (
	commonAdvice    = "it walks the whole keyspace in one command and Redis is single-threaded, so every client waits while it runs and the stall grows with the total key count."
	namespaceAdvice = "For pattern deletes prefer a version/namespace key so no scan is needed."
	scanCaveat      = "SCAN can return a key twice and may miss keys written while it runs."
)

func message(label string, client *redisClientInfo) string {
	var iteration string
	switch {
	case client.flavour == ioredis:
		iteration = "Iterate with `for await (const batch of " + label + ".scanStream({ match, count: 100 }))`"
	case client.major != nil && *client.major < nodeRedisArrayIteratorMajor:
		iteration = "Iterate with `for await (const key of " + label + ".scanIterator({ MATCH, COUNT: 100 }))` (yields one key per step)"
	default:
		iteration = "Iterate with `" + label + ".scanIterator({ MATCH, COUNT: 100 })` (yields keys one by one in v4, arrays in v5)"
	}
	return "`" + label + ".keys()` blocks Redis: " + commonAdvice + " " + iteration + ". " + namespaceAdvice + " Caveat: " + scanCaveat
}

func Check(context *rule.Context, node *ast.Node) {
	if !ast.IsCallExpression(node) {
		return
	}
	callee := tsx.Unreparse(node.Expression())
	method := redisMethodName(callee)
	if !isKeysCall(node, method) {
		return
	}
	receiver := tsx.Unreparse(callee.Expression())
	client := redisClient(context.FS(), receiver, context.Checker)
	if client == nil {
		return
	}
	context.Report(method, "redis-keys-command", message(requestnode.ReceiverLabel(receiver), client), "", nil)
}
