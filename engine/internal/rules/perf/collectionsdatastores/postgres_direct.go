package collectionsdatastores

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func init() {
	rule.RegisterDirect(rule.Direct{
		Checker: "perf", Entry: "checkPostgresCall", Unit: unitID, Run: replayPostgresCalls,
	})
}

func replayPostgresCalls(call *rule.DirectCall) ([]*rule.Finding, error) {
	context := call.Context
	if context == nil || context.Checker == nil {
		return nil, rule.Unsupported("checkPostgresCall requires a file and type checker")
	}
	calls, err := postgresDirectCalls(context, call.Arguments)
	if err != nil {
		return nil, err
	}
	for _, query := range calls {
		// The indexed test forces repetition. Its source must still prove it in the Go checker.
		if string(call.Arguments["isRepeated"]) == "true" && !collections.IsRepeated(query, context.Checker) {
			return nil, rule.Unsupported("the recorded call is not repeated in this program")
		}
		CheckPostgresCall(query, context)
	}
	return context.Findings(), nil
}

func postgresDirectCalls(context *rule.Context, arguments map[string]json.RawMessage) ([]*ast.Node, error) {
	var calls []*ast.Node
	tsx.ForEachDescendant(context.File.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) {
			calls = append(calls, node)
		}
	})
	switch string(arguments["isPackageType"]) {
	case "true":
		packageTypeChecks.InFile(context, func() packageTypeCheck {
			return func(*ast.Node, []string, []string) bool { return true }
		})
	case `"clientOrLookupIsPg"`:
		var index int
		var lookupIsPg bool
		if json.Unmarshal(arguments["callIndex"], &index) != nil || index < 0 || index >= len(calls) ||
			json.Unmarshal(arguments["lookupIsPg"], &lookupIsPg) != nil {
			return nil, rule.Unsupported("invalid indexed Postgres call or lookup predicate")
		}
		method := queryMember(calls[index])
		if method == nil {
			return nil, rule.Unsupported("the indexed Postgres call has no query receiver")
		}
		// The selected receiver is always a client. The lookup predicate controls the other receivers
		// inspected while the rule checks whether the loop must execute SQL statements in order.
		client := context.NodeText(expressionOf(method))
		packageTypeChecks.InFile(context, func() packageTypeCheck {
			return func(receiver *ast.Node, _ []string, _ []string) bool {
				return lookupIsPg || context.NodeText(receiver) == client
			}
		})
		calls = calls[index : index+1]
	default:
		return nil, rule.Unsupported("unknown Postgres receiver predicate")
	}
	return calls, nil
}
