// Port of lib/reliability/default-numeric-sort.ts.
// numeric-array-default-sort: `sort()` or `toSorted()` without a comparator orders numbers as strings. The array and
// number type proofs live with the performance sort analysis, which this rule shares.
package coreuncaught

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/analyzers/rel"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/collectionsdatastores"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coreresource"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/relmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const unitID = "R-rel-core-uncaught"

func init() {
	rule.Register(rule.Entry{Hook: rel.HookFile, Name: "json-cast#checkJsonCasts", Unit: unitID,
		Rules: []string{jsonCastRuleID}, File: CheckJsonCasts})
	rule.Register(rule.Entry{Hook: rel.HookFile, Name: "uncaught-exception#checkUncaughtException", Unit: unitID,
		Rules: []string{"uncaught-exception-continues"}, File: CheckUncaughtException})
	rule.Register(rule.Entry{Hook: rel.HookFile, Name: "default-numeric-sort#checkDefaultNumericSorts", Unit: unitID,
		Rules: []string{"numeric-array-default-sort"}, File: CheckDefaultNumericSorts})
}

// CheckDefaultNumericSorts ports checkDefaultNumericSorts (sourceFile, file, checker are in context); findings go to context.Emit.
func CheckDefaultNumericSorts(context *rule.Context) {
	file := rel.RelativeFile(context)
	if coreresource.IsVendoredOrGenerated(context.File, file) {
		return
	}
	// The shared sort proof calls Report, but reliability owns this finding's shape.
	sortContext := rule.NewContext(context.Scan, context.Program, context.File, context.Pillar)
	sortContext.Checker = context.Checker
	sortContext.Reporter = func(_ *rule.Context, node *ast.Node, ruleID, message, contextualReason string, _ *rule.Object) {
		finding := coreresource.FindingAt(context.File, file, node, ruleID, message)
		finding.SetIf(contextualReason != "", "contextualReason", contextualReason)
		context.Emit(finding)
	}
	relmisc.WalkNodes(context.File.AsNode(), func(node *ast.Node) bool {
		if coresyntaxast.IsMemberCall(node) {
			method := tsx.Unreparse(node.Expression()).Name().Text()
			if method == "sort" || method == "toSorted" {
				collectionsdatastores.CheckDefaultNumericSort(node, sortContext)
			}
		}
		return false
	}, nil)
}
