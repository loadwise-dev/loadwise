// Port of lib/performance/datastores/redis-client.ts.
package requestnode

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

var IOREDIS_PACKAGES = []string{"ioredis"}
var NODE_REDIS_PACKAGES = []string{"redis", "@redis/client"}
var redisReceivers = []string{"Redis", "Cluster", "RedisClient", "RedisClientType", "RedisCluster", "RedisClusterType"}

// CandidateSymbols is candidateSymbols.
func CandidateSymbols(typ *checker.Type) []*ast.Symbol {
	// node-redis exposes its client as an intersection alias, so the class symbol sits on a member.
	members := []*checker.Type{typ}
	if typ.Flags()&checker.TypeFlagsIntersection != 0 {
		members = typ.Types()
	}
	var symbols []*ast.Symbol
	if alias := typ.Alias(); alias != nil {
		symbols = append(symbols, alias.Symbol())
	} else {
		symbols = append(symbols, nil)
	}
	for _, member := range members {
		symbols = append(symbols, member.Symbol())
	}
	var candidates []*ast.Symbol
	for _, symbol := range symbols {
		if symbol != nil && slices.Contains(redisReceivers, symbol.Name) {
			candidates = append(candidates, symbol)
		}
	}
	return candidates
}

// ReceiverLabel is receiverLabel.
func ReceiverLabel(receiver *ast.Node) string {
	expression := skipOuterExpressions(receiver)
	if ast.IsIdentifier(expression) {
		return expression.Text()
	}
	if ast.IsPropertyAccessExpression(expression) {
		return expression.Name().Text()
	}
	return "redis"
}
