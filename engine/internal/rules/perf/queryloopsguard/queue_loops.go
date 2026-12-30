package queryloopsguard

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/ormorm"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collections"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopstransaction"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const queueLoopsRuleID = "queue-add-in-loop"

var (
	queuePackageType     = rule.NewKey[func(*ast.Node, []string, []string) bool]("R-perf-query-loops-guard.queuePackageType")
	queuePackagePresence = rule.NewKey[bool](unitID + ".queuePackagePresence")
	queuePackages        = []string{"bullmq", "bull", "@types/bull"}
)

// What the addBulk fix may call on the collection a for-of walks: `.map` exists only on arrays, any
// other iterable goes through Array.from, and a collection typed any or unknown gets no rewrite.
func collectionKind(owner model.RepeatOwner, typeChecker *checker.Checker) string {
	if !ast.IsForOfStatement(owner) {
		return ""
	}
	collection := typeChecker.GetTypeAtLocation(tsx.Unreparse(owner.Expression()))
	members := []*checker.Type{collection}
	if collection.IsUnion() {
		members = collection.Types()
	}
	for _, member := range members {
		if member.Flags()&(checker.TypeFlagsAny|checker.TypeFlagsUnknown) != 0 {
			return ""
		}
	}
	for _, member := range members {
		if !collections.IsArrayType(member, typeChecker) {
			return "iterable"
		}
	}
	return "array"
}

func queueLabel(receiver *ast.Node) string {
	expression := ast.SkipOuterExpressions(receiver, ast.OEKAll)
	if ast.IsIdentifier(expression) {
		return expression.Text()
	}
	if ast.IsPropertyAccessExpression(expression) {
		return expression.Name().Text()
	}
	return "queue"
}

func isQueueAdd(call *ast.Node, context *model.PerformanceRuleContext) bool {
	callee := tsx.Unreparse(call.Expression())
	if name, known := coresyntaxast.StaticMemberName(callee); !known || name != "add" {
		return false
	}
	isPackageType := queuePackageType.InFile(context.Context, func() func(*ast.Node, []string, []string) bool {
		return perfanalysis.CreatePackageTypeChecker(context.FS(), context.Checker)
	})
	return isPackageType(tsx.Unreparse(callee.Expression()), queuePackages, []string{"Queue"})
}

// Bull has no unresolved-client fallback in perfanalysis. A wrapper can only
// match if this program includes a declaration from one of the queue packages.
func programHasQueuePackage(program *rule.Program) bool {
	if program == nil || program.TS == nil {
		return true
	}
	return queuePackagePresence.InProgram(program, func() bool {
		for _, source := range program.TS.SourceFiles() {
			if name, ok := perfanalysis.PackageOf(source.AsNode()); ok && slices.Contains(queuePackages, name) {
				return true
			}
		}
		return false
	})
}

// Per declaration: the queue `add` call a project wrapper makes once per call, if any.
var wrappedAdds = rule.NewKey[map[*ast.Node]*ast.Node]("R-perf-query-loops-guard.wrappedAdds")

// A project function such as `private add(job) { return this.queue.add(job.name, job) }` that
// enqueues one job.
func wrappedQueueAdd(call *ast.Node, context *model.PerformanceRuleContext) *ast.Node {
	if !programHasQueuePackage(context.Program) {
		return nil
	}
	signature := context.Checker.GetResolvedSignature(call)
	if signature == nil {
		return nil
	}
	declaration := signature.Declaration()
	if declaration == nil || !ast.IsFunctionLike(declaration) || declaration.Body() == nil {
		return nil
	}
	body := tsx.Unreparse(declaration.Body())
	if ast.GetSourceFileOfNode(declaration).IsDeclarationFile {
		return nil
	}
	cache := wrappedAdds.InProgram(context.Program, func() map[*ast.Node]*ast.Node {
		return make(map[*ast.Node]*ast.Node)
	})
	if cached, ok := cache[declaration]; ok {
		return cached
	}
	var found *ast.Node
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if found != nil || node != body && ast.IsFunctionLike(node) {
			return
		}
		if ast.IsCallExpression(node) && isQueueAdd(node, context) && collections.FindRepeatOwner(node, context.Checker) == nil {
			found = node
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(body)
	cache[declaration] = found
	return found
}

func isStaticLoopCallee(callee *ast.Node) bool {
	if !ast.IsElementAccessExpression(callee) {
		return ast.IsPropertyAccessExpression(callee) || ast.IsIdentifier(callee)
	}
	_, known := coresyntaxast.StaticMemberName(callee)
	return known
}

// QueueLoopsCheck is check.
func QueueLoopsCheck(node *ast.Node, context *model.PerformanceRuleContext) {
	callee := tsx.Unreparse(node.Expression())
	if !isStaticLoopCallee(callee) {
		return
	}
	if !context.IsRepeated(node) {
		return
	}
	direct := isQueueAdd(node, context)
	var wrapped *ast.Node
	var send *queryloopstransaction.LibrarySendInfo
	if !direct {
		wrapped = wrappedQueueAdd(node, context)
		if wrapped == nil {
			send = queryloopstransaction.LibrarySend(node, context.Context)
			if send == nil {
				return
			}
		}
	}
	owner := collections.FindRepeatOwner(node, context.Checker)
	if owner == nil || ormorm.IsSequentialByDesign(node, owner) || ormorm.IteratesArrayLiteral(owner) {
		return
	}
	if send != nil {
		// Reported on the whole callee: the addBulk rewrite is BullMQ's.
		context.Report(callee, queueLoopsRuleID, queryloopstransaction.LibrarySendMessage(send, callee), send.ContextualReason, nil)
		return
	}
	if wrapped != nil {
		label := queueLabel(tsx.Unreparse(tsx.Unreparse(wrapped.Expression()).Expression()))
		// Reported on the whole callee: the addBulk rewrite applies only to a direct Queue.add.
		context.Report(callee, queueLoopsRuleID,
			"`"+context.NodeText(callee)+"()` enqueues one job per item through `"+label+".add`, and each call is its own Redis round trip (a MULTI/EXEC script). Add a variant that collects the jobs and sends them with `"+label+".addBulk(jobs)` in one call. Ignore if a later job needs the earlier job's result or id.", "", nil)
		return
	}
	label := queueLabel(tsx.Unreparse(callee.Expression()))
	var anchor *ast.Node
	var details *rule.Object
	if ast.IsElementAccessExpression(callee) {
		// Only the dot-access form is supported by the addBulk rewrite.
		anchor = callee.AsElementAccessExpression().ArgumentExpression
	} else {
		anchor = callee.Name()
		if kind := collectionKind(owner, context.Checker); kind != "" {
			details = rule.NewObject().Set("collectionKind", kind)
		}
	}
	context.Report(anchor, queueLoopsRuleID,
		"`"+label+".add` enqueues one job per item, and each call is its own Redis round trip (a MULTI/EXEC script). Collect the jobs and send them with `"+label+".addBulk(jobs)` in one call. Ignore if a later job needs the earlier job's result or id.", "", details)
}
