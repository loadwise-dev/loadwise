package queryloopsquery

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
)

// Each tick or event arrives independently. Keep the ordinary repeat owner
// for other rules, but do not suggest batching across future emissions.
func consumesLiveEvents(owner *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsForOfStatement(owner) || owner.AsForInOrOfStatement().AwaitModifier == nil {
		return false
	}
	iterable := ast.SkipOuterExpressions(owner.AsForInOrOfStatement().Expression, ast.OEKAll)
	if !ast.IsCallExpression(iterable) {
		return false
	}
	callee := iterable.Expression()
	if name, ok := collections.ImportedName(callee, typeChecker, []string{"node:events", "events"}); ok {
		return name == "on"
	}
	name, ok := collections.ImportedName(callee, typeChecker, []string{"node:timers/promises", "timers/promises"})
	return ok && name == "setInterval"
}

// ShouldReportLoopQuery treats the zero LoopQueryOptions as no options; a nil Owner means the default
// findRepeatOwner(call, checker).
func ShouldReportLoopQuery(call model.QueryCall, typeChecker *checker.Checker, options model.LoopQueryOptions) bool {
	family, method, owner, insertRows := options.Family, options.Method, options.Owner, options.InsertRows
	if owner == nil {
		owner = collections.FindRepeatOwner(call, typeChecker)
	}
	if owner == nil ||
		consumesLiveEvents(owner, typeChecker) ||
		ormorm.AdvancesLoopCondition(call, owner, typeChecker) ||
		runsAtMostOnce(call, owner, typeChecker) ||
		probesUntilFree(call, owner, typeChecker) ||
		retriesUntilSuccess(call, owner, typeChecker) {
		return false
	}
	if isBoundedLoop(owner, typeChecker) || matchesOneItemValue(call, owner, typeChecker) {
		return false
	}
	if IsMemoised(call, typeChecker, owner) || onFailurePath(call) {
		return false
	}
	if insertRows != nil && IsBatchCollection(insertRows, owner, typeChecker, 0) {
		return false
	}
	// Tagged templates such as a raw Prisma statement have no argument list.
	var queryOptions *ast.Node
	if ast.IsCallExpression(call) {
		queryOptions = astkit.Argument(call, 0)
	}
	bulkRead := (family == "Prisma" &&
		(method == "groupBy" || method == "findMany" || method == "deleteMany" || method == "updateMany")) ||
		(family == "TypeORM" && (method == "find" || method == "findBy"))
	if !bulkRead || queryOptions == nil {
		return true
	}
	filter := queryOptions
	if method != "findBy" {
		filter = collections.ReadProperty(queryOptions, "where")
	}
	var familyName *string
	if family != "" {
		familyName = &family
	}
	return !BatchPredicate(filter, owner, typeChecker, familyName, 0) &&
		!advancesPageCursor(call, owner, queryOptions, typeChecker)
}
