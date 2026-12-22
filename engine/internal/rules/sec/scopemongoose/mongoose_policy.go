// Port of lib/security/scope/mongoose-policy.ts.
//
// `mongoose-scope-unverified`: verify the configured row scope for Mongoose model operations.
package scopemongoose

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const ruleId = "mongoose-scope-unverified"

var aggregateExecutors = jskit.SetOf("catch", "cursor", "exec", "explain", "finally", "then")
var primaryKeyCalls = jskit.SetOf("findById", "findByIdAndUpdate", "findByIdAndDelete")

// Query methods that add filter conditions after the model call.
var chainedConditions = jskit.SetOf("where", "and", "or", "nor", "merge", "setQuery", "find", "findOne", "equals")
var scopePreservingReads = jskit.SetOf("exec", "lean", "limit", "maxTimeMS", "populate", "select", "session", "skip", "sort", "then")

var mongooseScopes = rule.NewKey[scopeTable]("scopemongoose.mongoose-scopes")

// mongooseModelTarget is ModelTarget of mongoose-policy.ts (renamed: sequelize-policy.ts has its own, and the function
// modelTarget takes the TypeScript name). compilation is nil when undefined.
type mongooseModelTarget struct {
	name        string
	compilation *ast.Node
}

// compiledModel is `model('Invoice', schema)` or `mongoose.model(...)`, also behind `models.Invoice ?? ...`.
func compiledModel(fileSystem vfs.FS, initializer *ast.Node, typeChecker *checker.Checker) *mongooseModelTarget {
	directCompilation := plain(initializer)
	node := directCompilation
	for node != nil && ast.IsBinaryExpression(node) {
		node = plain(tsx.Unreparse(node.AsBinaryExpression().Right))
	}
	if node == nil || !ast.IsCallExpression(node) {
		return nil
	}
	callee := plain(expressionOf(node))
	named := callee
	if ast.IsPropertyAccessExpression(callee) {
		named = callee.Name()
	}
	if !ast.IsIdentifier(named) || named.Text() != "model" || !perfanalysis.DeclaredInPackage(fileSystem, callee, typeChecker, mongoosePackages) {
		return nil
	}
	name, _ := stringValue(argumentAt(tsx.Arguments(node), 0))
	if name == "" {
		return nil
	}
	target := &mongooseModelTarget{name: name}
	if node == directCompilation {
		target.compilation = node
	}
	return target
}

// injectedModel: `@InjectModel(Invoice.name) private invoices: Model<Invoice>` in NestJS names the model by class.
func injectedModel(declaration *ast.Node) string {
	for _, decorator := range perfanalysis.DecoratorsOf(declaration) {
		call := perfanalysis.DecoratorCall(decorator)
		if call == nil || call.Name != "InjectModel" {
			continue
		}
		argument := plain(argumentAt(call.Args, 0))
		if argument != nil &&
			ast.IsPropertyAccessExpression(argument) &&
			argument.Name().Text() == "name" &&
			ast.IsIdentifier(expressionOf(argument)) {
			return expressionOf(argument).Text()
		}
		name, _ := stringValue(argument)
		return name
	}
	return ""
}

func modelTarget(fileSystem vfs.FS, receiver *ast.Node, typeChecker *checker.Checker) *mongooseModelTarget {
	node := plain(receiver)
	if ast.IsCallExpression(node) {
		return compiledModel(fileSystem, node, typeChecker)
	}
	name := node
	if ast.IsPropertyAccessExpression(node) {
		name = node.Name()
	}
	if !ast.IsIdentifier(name) {
		return nil
	}
	declaration := secmisc.ResolvedDeclaration(name, typeChecker)
	if declaration == nil {
		return nil
	}
	if ast.IsVariableDeclaration(declaration) {
		return compiledModel(fileSystem, tsx.Unreparse(declaration.Initializer()), typeChecker)
	}
	if ast.IsParameterDeclaration(declaration) || ast.IsPropertyDeclaration(declaration) {
		if injected := injectedModel(declaration); injected != "" {
			return &mongooseModelTarget{name: injected}
		}
	}
	return nil
}

// modelQueryTarget is ScopedModelQuery (renamed: the function scopedModelQuery takes the TypeScript name).
type modelQueryTarget struct {
	operation string
	site      *ast.Node
	model     *mongooseModelTarget
	scope     *scopePolicy
}

func scopedModelQuery(call *ast.Node, context *model.SecurityRuleContext) *modelQueryTarget {
	scopes := scopeTableOf(context.Scan, mongooseScopes, "mongooseScopes")
	operation := methodName(call)
	receiver := secmisc.ReceiverOf(call)
	if scopes == nil || operation == "" || receiver == nil || ast.IsOptionalChain(call) {
		return nil
	}
	if !(secmisc.MongoOperations[operation] || primaryKeyCalls[operation] || operation == "create" || operation == "exists") {
		return nil
	}
	access := expressionOf(call)
	site := access
	if ast.IsPropertyAccessExpression(access) {
		site = access.Name()
	}
	fileSystem := context.FS()
	if !declaredQueryMethod(fileSystem, call, context.Checker) {
		return nil
	}
	target := modelTarget(fileSystem, receiver, context.Checker)
	if target == nil || !scopes.hasOwn(target.name) {
		return nil
	}
	return &modelQueryTarget{operation: operation, site: site, model: target, scope: scopes[target.name]}
}

// queryShapeInfo is QueryShape (`ReturnType<typeof queryShape>`; renamed because the function queryShape takes the
// TypeScript name).
type queryShapeInfo struct {
	directChain     []QueryStep
	end             *ast.Node
	stored          storedQueryTrace
	chain           []QueryStep
	hasFilter       bool
	filterIndex     int
	filterArguments []*ast.Node
	laterSteps      []QueryStep
}

func queryShape(fileSystem vfs.FS, call *ast.Node, operation string, typeChecker *checker.Checker) queryShapeInfo {
	directChain := secmisc.ChainedCalls(call, true)
	lastCall := call
	if len(directChain) > 0 {
		lastCall = directChain[len(directChain)-1].Call
	}
	end := sharedmisc.OutermostExpression(lastCall)
	stored := storedQuerySteps(fileSystem, end, typeChecker, operation == "aggregate")
	chain := append(append([]QueryStep{}, directChain...), stored.steps...)
	hasFilter := operation != "create" && operation != "insertMany" && operation != "insertOne" && operation != "aggregate" && operation != "estimatedDocumentCount"
	replacedFilter := -1
	if hasFilter {
		replacedFilter = findLastIndexOf(chain, func(step QueryStep) bool {
			return step.Name == "setQuery" && declaredQueryMethod(fileSystem, step.Call, typeChecker)
		})
	}
	filterIndex := 0
	if operation == "distinct" {
		filterIndex = 1
	}
	filterArguments := append([]*ast.Node{}, tsx.Arguments(call)...)
	if replacedFilter >= 0 {
		// Assigning past the end of a JavaScript array extends it with holes.
		for len(filterArguments) <= filterIndex {
			filterArguments = append(filterArguments, nil)
		}
		filterArguments[filterIndex] = argumentAt(tsx.Arguments(chain[replacedFilter].Call), 0)
	}
	return queryShapeInfo{
		directChain:     directChain,
		end:             end,
		stored:          stored,
		chain:           chain,
		hasFilter:       hasFilter,
		filterIndex:     filterIndex,
		filterArguments: filterArguments,
		laterSteps:      sliceFrom(chain, replacedFilter+1),
	}
}

func preservesHookScope(fileSystem vfs.FS, step QueryStep, typeChecker *checker.Checker) bool {
	if !scopePreservingReads[step.Name] || (step.Name == "exec" && len(tsx.Arguments(step.Call)) != 0) {
		return false
	}
	if declaredQueryMethod(fileSystem, step.Call, typeChecker) {
		return true
	}
	if step.Name != "then" {
		return false
	}
	receiver := secmisc.ReceiverOf(step.Call)
	if receiver == nil {
		receiver = step.Call
	}
	return perfanalysis.TypeFromPackage(typeChecker.GetTypeAtLocation(receiver), mongoosePackages, []string{"Query"})
}

func verifiedByHook(call *ast.Node, operation string, hook HookEvidence, query queryShapeInfo, context *model.SecurityRuleContext) bool {
	if operation != "find" && operation != "findOne" {
		return false
	}
	// The third argument is query options, which can disable middleware.
	arguments := tsx.Arguments(call)
	if hook != hookEvidenceTrusted || len(arguments) > 2 || someOf(arguments, ast.IsSpreadElement) {
		return false
	}
	terminal := ""
	if len(query.directChain) > 0 {
		terminal = query.directChain[len(query.directChain)-1].Name
	}
	endParent := tsx.Parent(query.end)
	immediateUse := ast.IsAwaitExpression(endParent) ||
		ast.IsExpressionStatement(endParent) ||
		terminal == "exec" ||
		terminal == "then"
	if !immediateUse {
		return false
	}
	fileSystem := context.FS()
	execIndex := findIndexOf(query.chain, func(step QueryStep) bool {
		return step.Name == "exec" && len(tsx.Arguments(step.Call)) == 0 && declaredQueryMethod(fileSystem, step.Call, context.Checker)
	})
	hookSteps := query.chain
	if execIndex >= 0 {
		hookSteps = query.chain[:execIndex+1]
	}
	return everyOf(hookSteps, func(step QueryStep) bool { return preservesHookScope(fileSystem, step, context.Checker) }) &&
		!hasGlobalPlugin(context)
}

func reportScope(target *modelQueryTarget, context *model.SecurityRuleContext, detail string, contextualReason string) {
	message := secmisc.ScopeMessage(target.model.name, detail)
	context.Report(target.site, ruleId, message, contextualReason, nil)
}

func reportQueryChanges(target *modelQueryTarget, query queryShapeInfo, context *model.SecurityRuleContext) bool {
	fileSystem := context.FS()
	filter := argumentAt(query.filterArguments, query.filterIndex)
	clones := laterCloneFilterChanges(fileSystem, query.end, query.stored.execution, filter, target.scope, context.Checker)
	for _, clone := range clones {
		cloneTarget := *target
		cloneTarget.site = clone.site
		if clone.opaque {
			reportScope(&cloneTarget, context, "Verify the filter for the cloned query.", "Verify the scope after the clone is reconfigured.")
		} else {
			reportScope(&cloneTarget, context, "The cloned query changes the configured scope filter before it executes.", "")
		}
	}
	if query.stored.opaque ||
		reportsEscapedQuery(query.end) ||
		someOf(query.directChain, func(step QueryStep) bool { return hasOpaqueQueryMethod(fileSystem, step, context.Checker) }) {
		reportScope(
			target,
			context,
			"Verify the filter when the stored query executes.",
			"The stored query passes through control flow or an unsupported use.",
		)
		return true
	}
	var changed scopeChangeState
	if change := lastScopeChange(query.laterSteps, filter, target.scope, context.Checker); change != nil {
		changed = change.state
	}
	if changed == "" || changed == scopeChangeTrusted {
		return false
	}
	reason := ""
	if changed == scopeChangeOpaque {
		reason = "Chained query conditions need a separate scope review."
	}
	reportScope(target, context, "A chained condition changes the scope of the query. Verify the final filter.", reason)
	return true
}

func hasFluentForeignStages(fileSystem vfs.FS, chain []QueryStep, typeChecker *checker.Checker) bool {
	return someOf(chain, func(step QueryStep) bool {
		return (step.Name == "lookup" || step.Name == "graphLookup" || step.Name == "unionWith" || step.Name == "append" || step.Name == "facet") &&
			declaredQueryMethod(fileSystem, step.Call, typeChecker)
	})
}

func aggregateScopeUncertain(fileSystem vfs.FS, query queryShapeInfo, typeChecker *checker.Checker) bool {
	accessorIndex := findIndexOf(query.directChain, func(step QueryStep) bool {
		return step.Name == "pipeline" && declaredQueryMethod(fileSystem, step.Call, typeChecker)
	})
	if accessorIndex >= 0 {
		return pipelineExposed(query.directChain[accessorIndex].Call, typeChecker)
	}
	if someOf(query.directChain, func(step QueryStep) bool {
		return aggregateExecutors[step.Name] && declaredQueryMethod(fileSystem, step.Call, typeChecker)
	}) {
		return false
	}
	return query.stored.opaque || reportsEscapedQuery(query.end)
}

func reportRemainingQueryEvidence(target *modelQueryTarget, query queryShapeInfo, hook HookEvidence, provenHook bool, context *model.SecurityRuleContext) {
	fileSystem := context.FS()
	if target.operation == "aggregate" && hasFluentForeignStages(fileSystem, query.chain, context.Checker) {
		reportScope(
			target,
			context,
			"Verify scope in fluent aggregation stages.",
			"Fluent foreign or composed stages need separate scope review.",
		)
		return
	}
	if target.operation == "aggregate" && aggregateScopeUncertain(fileSystem, query, context.Checker) {
		reportScope(
			target,
			context,
			"Verify the pipeline before the aggregate executes.",
			"The aggregate or its mutable pipeline is passed to an unsupported use.",
		)
		return
	}
	if hook == HookEvidence(hookEffectReplaced) || hook == HookEvidence(hookEffectOpaque) {
		reason := "A query hook passes the query or its filter to code whose effect on scope cannot be verified."
		if hook == HookEvidence(hookEffectReplaced) {
			reason = "A visible query hook replaces the caller filter without proving the configured scope."
		}
		reportScope(target, context, "Verify the filter applied by query middleware.", reason)
		return
	}
	if query.hasFilter && !provenHook && reportQueryChanges(target, query, context) {
		return
	}
	if someOf(query.chain, func(step QueryStep) bool { return step.Name == "populate" }) {
		reportScope(
			target,
			context,
			"Populated documents come from other models. Verify their scope separately.",
			"Populated paths need a separate scope review.",
		)
	}
}

func inspectModelQuery(call *ast.Node, target *modelQueryTarget, context *model.SecurityRuleContext) {
	operation, schemaModel, scope := target.operation, target.model, target.scope
	query := queryShape(context.FS(), call, operation, context.Checker)
	hookOperation := operation
	if operation == "exists" {
		hookOperation = "findOne"
	}
	var hook HookEvidence
	if schemaModel.compilation != nil && query.hasFilter {
		hook = cachedScopeHook(context.FS(), schemaModel.compilation, hookOperation, scope, context)
	}
	provenHook := verifiedByHook(call, operation, hook, query, context)
	var evidence *secmisc.MongoEvidenceResult
	if !provenHook {
		evidence = secmisc.MongoEvidence(hookOperation, query.filterArguments, scope.policy, context.Checker, true)
	}
	if evidence != nil {
		// `Invoice.find().where({ organizationId })` adds its conditions after the call this check reads.
		chainedFilter := someOf(query.laterSteps, func(step QueryStep) bool { return chainedConditions[step.Name] })
		contextualReason := evidence.ContextualReason
		if contextualReason == "" && chainedFilter {
			contextualReason = "Chained query conditions need a separate scope review."
		}
		reportScope(target, context, evidence.Detail, contextualReason)
		return
	}
	reportRemainingQueryEvidence(target, query, hook, provenHook, context)
}

func check(node *ast.Node, context *model.SecurityRuleContext) {
	target := scopedModelQuery(node, context)
	if target == nil {
		return
	}
	operation, scope := target.operation, target.scope
	if !context.StrictNullChecks() {
		reportScope(target, context, "Enable strictNullChecks to verify the scope value.", "")
		return
	}
	if primaryKeyCalls[operation] {
		reportScope(target, context, "An _id lookup does not prove the scope. Filter by _id and "+scope.Field+".", "")
		return
	}
	inspectModelQuery(node, target, context)
}

// MongoosePolicyNamespace is the `import * as` namespace of mongoose-policy.ts (its `checks` export). The brief names it Namespace for all four
// policy files; one package cannot hold four, so the file prefix is added.
var MongoosePolicyNamespace = model.SecurityCheckModule{Checks: callExpressionChecks(check)}
