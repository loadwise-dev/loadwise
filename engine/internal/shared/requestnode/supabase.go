// Port of lib/performance/datastores/supabase.ts.
package requestnode

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

var supabasePackages = []string{"@supabase/supabase-js"}

// SupabaseReadSteps is supabaseReadSteps (a Set, so insertion-ordered).
var SupabaseReadSteps = jskit.NewSet(
	"select", "eq", "neq", "gt", "gte", "lt", "lte", "like", "ilike", "is", "in", "contains", "containedBy",
	"overlaps", "rangeGt", "rangeGte", "rangeLt", "rangeLte", "rangeAdjacent", "not", "textSearch",
	"throwOnError", "abortSignal", "returns", "overrideTypes", "filter", "match", "or", "order", "range",
	"limit", "single", "maybeSingle",
)

var headKeys = []string{"head"}

func selectsHeadOnly(options *ast.Node, typeChecker *checker.Checker) bool {
	argument := sharedmisc.UnwrapExpression(options)
	if argument == nil {
		return false
	}
	var alias *ast.Node
	if ast.IsIdentifier(argument) {
		alias = argument
	}
	value := argument
	if alias != nil {
		value = sharedmisc.ConstInitializer(alias, typeChecker)
	}
	if value == nil || !ast.IsObjectLiteralExpression(value) {
		return false
	}
	head, _ := coresyntaxast.EffectiveProperty(value, "head", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
	if head == nil || !ast.IsPropertyAssignment(head) {
		return false
	}
	initializer := sharedmisc.UnwrapExpression(head.Initializer())
	if initializer == nil || initializer.Kind != ast.KindTrueKeyword {
		return false
	}
	return alias == nil ||
		(ast.GetSourceFileOfNode(value) == ast.GetSourceFileOfNode(alias) &&
			!MayWriteLimit(value, alias, headKeys, headKeys, typeChecker))
}

// SupabaseReadResult is the object literal supabaseRead returns.
type SupabaseReadResult struct {
	Steps    *jskit.Set[string]
	HeadOnly bool
	InValues []*ast.Node
}

// SupabaseRead is supabaseRead; nil where TypeScript returns undefined.
func SupabaseRead(call *ast.Node, context *model.PerformanceRuleContext) *SupabaseReadResult {
	current := call
	steps := jskit.NewSet[string]()
	inValues := []*ast.Node{}
	previous := ""
	headOnly := false
	for ast.IsPropertyAccessExpression(expressionOf(current)) {
		access := expressionOf(current)
		method := access.Name().Text()
		if method == "from" {
			if previous == "select" &&
				declaredInPackage(context.Context, access, supabasePackages) &&
				isPackageType(context.Context, access.Expression(), supabasePackages, []string{"SupabaseClient"}) {
				return &SupabaseReadResult{Steps: steps, HeadOnly: headOnly, InValues: inValues}
			}
			return nil
		}
		receiver := skipOuterExpressions(access.Expression())
		if !SupabaseReadSteps.Has(method) || !ast.IsCallExpression(receiver) {
			return nil
		}
		steps.Add(method)
		if method == "select" {
			headOnly = selectsHeadOnly(astkit.Argument(current, 1), context.Checker)
		}
		if method == "in" && astkit.Argument(current, 1) != nil {
			inValues = append(inValues, astkit.Argument(current, 1))
		}
		previous = method
		current = receiver
	}
	return nil
}
