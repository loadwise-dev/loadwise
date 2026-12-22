package requestnode2

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers/perf"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestwebhook"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

var (
	parallelReadPolicy = rule.NewKey[model.ParallelReadGroups](unitID + ".parallelReads")
	cliReasons         = rule.NewKey[string](unitID + ".phase5CliReason")
	packageTypeChecks  = rule.NewKey[func(*ast.Node, []string, []string) bool](unitID + ".isPackageType")
)

func init() {
	rule.Register(rule.Entry{
		Hook: perf.HookBlock, Name: "query-loops/parallel-reads#checkParallelReads", Unit: unitID,
		Rules: []string{"known-reads-awaited-serially"},
		Node: func(context *rule.Context, block *ast.Node) {
			groups := parallelReadPolicy.InProgram(context.Program, func() model.ParallelReadGroups {
				return parallelReadsFromPolicy(context.Scan.Policy.Data["parallelReads"])
			})
			if groups != nil {
				CheckParallelReads(block, context, groups)
			}
		},
	}, rule.Entry{
		Hook: perf.HookCall, Name: "request/pure-js-hashing#check", Unit: unitID,
		Rules: []string{"password-hash-pure-js"},
		Node:  func(context *rule.Context, call *ast.Node) { Check(call, context) },
	}, rule.Entry{
		Hook: perf.HookCall, Name: "request/backend-mastery#check", Unit: unitID,
		Rules: []string{"sql-select-star-in-query", "sequential-http-in-loop", "check-then-update-race", "payment-missing-idempotency-key", "webhook-missing-idempotency-check"},
		Node:  func(context *rule.Context, call *ast.Node) { CheckBackendMasteryCall(call, context) },
	}, rule.Entry{
		Hook: perf.HookNode, Name: "request/phase5-rules#checkPhase5PerfNode", Unit: unitID,
		Rules: []string{"unbounded-promise-all", "mongoose-missing-lean", "mikroorm-missing-identity-map-bypass", "sequelize-missing-raw", "graphql-n-plus-one-resolver", "react-context-value-recreated", "node-event-listener-leak", "json-stringify-in-loop"},
		Node: func(context *rule.Context, node *ast.Node) {
			reason := cliReasons.InFile(context, func() string { return Phase5CliReason(context.File, context) })
			CheckPhase5PerfNode(node, context.File, context, reason)
		},
	}, rule.Entry{
		Hook: perf.HookFileEndFull, Name: "request/backend-mastery#checkFileRouteWebhooks", Unit: unitID,
		Rules: []string{"webhook-missing-idempotency-check"},
		File: func(context *rule.Context) {
			requestwebhook.CheckFileRouteWebhooks(context.File, performanceContext(context))
		},
	})
}

func isPackageType(context *rule.Context, node *ast.Node, packages, typeNames []string) bool {
	check := packageTypeChecks.InFile(context, func() func(*ast.Node, []string, []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return check(node, packages, typeNames)
}

func performanceContext(context *rule.Context) *model.PerformanceRuleContext {
	return &model.PerformanceRuleContext{Context: context}
}

// serializedContractGroups lists the contracts of the serialized module map, or false when the map is malformed.
func serializedContractGroups(serialized map[string]any) ([]any, bool) {
	var groups []any
	modules, _ := serialized["$map"].([]any)
	for _, module := range modules {
		pair, _ := module.([]any)
		if len(pair) != 2 {
			return nil, false
		}
		byName, _ := pair[1].(map[string]any)
		exports, _ := byName["$map"].([]any)
		for _, exported := range exports {
			var complete bool
			if groups, complete = appendExportContracts(groups, exported); !complete {
				return nil, false
			}
		}
	}
	return groups, true
}

func appendExportContracts(groups []any, exported any) ([]any, bool) {
	binding, _ := exported.([]any)
	if len(binding) != 2 {
		return nil, false
	}
	exportName, ok := binding[0].(string)
	if !ok {
		return nil, false
	}
	contracts, _ := binding[1].(map[string]any)
	entries, _ := contracts["$set"].([]any)
	for _, entry := range entries {
		group, _ := entry.(map[string]any)
		names, _ := group["exports"].([]any)
		// The same contract is serialized once per export. Take its first copy.
		if len(names) > 0 && names[0] == exportName {
			groups = append(groups, entry)
		}
	}
	return groups, true
}

// The fixture exporter serializes the validated Map of Maps of Sets. Rebuild the
// original group list so each pair of exports shares the same group pointer.
func parallelReadsFromPolicy(raw json.RawMessage) model.ParallelReadGroups {
	var policy any
	if json.Unmarshal(raw, &policy) != nil {
		return nil
	}
	if serialized, ok := policy.(map[string]any); ok {
		groups, complete := serializedContractGroups(serialized)
		if !complete {
			return nil
		}
		policy = groups
	}
	groups, err := queryloopsguard.ValidateParallelReads(policy)
	if err != nil {
		return nil
	}
	return groups
}
