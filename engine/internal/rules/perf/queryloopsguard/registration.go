package queryloopsguard

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/perf"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/collections"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

const unitID = "R-perf-query-loops-guard"

func init() {
	registerCall := func(name string, check func(*ast.Node, *model.PerformanceRuleContext), ruleIDs ...string) {
		rule.Register(rule.Entry{
			Hook:  perf.HookCall,
			Name:  name,
			Unit:  unitID,
			Rules: ruleIDs,
			Node: func(context *rule.Context, node *ast.Node) {
				check(node, performanceContext.InFile(context, func() *model.PerformanceRuleContext {
					repeated := make(map[*ast.Node]bool)
					return &model.PerformanceRuleContext{
						Context: context,
						IsRepeated: func(node *ast.Node) bool {
							if known, ok := repeated[node]; ok {
								return known
							}
							repeated[node] = collections.IsRepeated(node, context.Checker)
							return repeated[node]
						},
					}
				}))
			},
		})
	}
	registerCall("request/password-hashing#checkPasswordHashing", CheckPasswordHashing, passwordHashRule, "node-sync-crypto-in-async")
	registerCall("query-loops/service-loops#check", ServiceLoopsCheck, serviceLoopsRuleID)
	registerCall("query-loops/queue-loops#check", QueueLoopsCheck, queueLoopsRuleID)
	registerCall("query-loops/guard-queries#check", Check, guardQueriesRuleID)
	registerCall("query-loops/notification-loops#check", NotificationLoopsCheck, notificationLoopsRuleID)
}

var performanceContext = rule.NewKey[*model.PerformanceRuleContext](unitID + ".performanceContext")
