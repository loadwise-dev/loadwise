// Port of lib/security/scope/knex-stored-query.ts.
//
// A Knex builder stored in a `const` and awaited or returned later in the same block:
// `const q = db('invoice'); if (status) q.where('status', status); return await q;`.
package scopedrizzle

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const cloneStep = "clone"

// Knex's `modify` hands the builder to other code. Any other reference to the stored builder, such as
// a helper argument, a callback or a `&&` operand, can widen it in the same unknown way.
const handedOffStep = "modify"

// builderUseResult is the `{ steps, executed, alias? }` object builderUse returns.
type builderUseResult struct {
	steps    []step
	executed bool
	// alias is nil when undefined.
	alias *ast.Node
}

// Read a chain from its receiver outward so an alias can be followed without rescanning the block. nil is undefined.
func builderUse(identifier *ast.Node, context *model.SecurityRuleContext) *builderUseResult {
	steps := []step{}
	current := sharedmisc.OutermostExpression(identifier)
	for ast.IsPropertyAccessExpression(tsx.Parent(current)) && expressionOf(tsx.Parent(current)) == current {
		access := tsx.Parent(current)
		call := tsx.Parent(access)
		if !ast.IsCallExpression(call) ||
			expressionOf(call) != access ||
			ast.IsOptionalChain(call) ||
			!isKnexMethod(access.Name(), context) {
			return nil
		}
		steps = append(steps, step{name: access.Name().Text(), call: call})
		current = sharedmisc.OutermostExpression(call)
	}
	parent := tsx.Parent(current)
	if ast.IsAwaitExpression(parent) || ast.IsReturnStatement(parent) {
		return &builderUseResult{steps: steps, executed: true}
	}
	if ast.IsExpressionStatement(parent) {
		return &builderUseResult{steps: steps, executed: false}
	}
	if ast.IsVariableDeclaration(parent) &&
		tsx.Unreparse(parent.Initializer()) == current &&
		ast.IsIdentifier(parent.Name()) &&
		ast.IsVariableDeclarationList(tsx.Parent(parent)) &&
		coresyntaxast.HasBitFlag(tsx.Parent(parent).Flags, ast.NodeFlagsConst) {
		return &builderUseResult{steps: steps, executed: false, alias: parent.Name()}
	}
	return nil
}

type executionPathKind string

const (
	executionPathCallback    executionPathKind = "callback"
	executionPathUnreachable executionPathKind = "unreachable"
	executionPathConditional executionPathKind = "conditional"
	executionPathDirect      executionPathKind = "direct"
)

func executionPath(reference *ast.Node, block *ast.Node) executionPathKind {
	conditional := false
	for child := reference; child != block; child = child.Parent {
		parent := child.Parent
		if ast.IsFunctionLike(parent) {
			return executionPathCallback
		}
		if ast.IsIfStatement(parent) && child != parent.Expression() {
			condition := ast.SkipOuterExpressions(parent.Expression(), ast.OEKAll)
			ifStatement := parent.AsIfStatement()
			if condition.Kind == ast.KindTrueKeyword && child == ifStatement.ElseStatement {
				return executionPathUnreachable
			}
			if condition.Kind == ast.KindFalseKeyword && child == ifStatement.ThenStatement {
				return executionPathUnreachable
			}
			if condition.Kind != ast.KindTrueKeyword && condition.Kind != ast.KindFalseKeyword {
				conditional = true
			}
		}
		if ast.IsIterationStatement(parent, false) || ast.IsTryStatement(parent) || ast.IsCaseBlock(parent) {
			conditional = true
		}
	}
	if conditional {
		return executionPathConditional
	}
	return executionPathDirect
}

// `q.clone()` copies the builder without changing it.
func clonedFrom(identifier *ast.Node) bool {
	access := tsx.Parent(identifier)
	return ast.IsPropertyAccessExpression(access) &&
		expressionOf(access) == identifier &&
		access.Name().Text() == cloneStep &&
		ast.IsCallExpression(tsx.Parent(access)) &&
		expressionOf(tsx.Parent(access)) == access
}

// storedDeclarationResult is the `{ name, statement, block }` object storedDeclaration returns.
type storedDeclarationResult struct {
	name      *ast.Node
	statement *ast.Node
	block     *ast.Node
}

// `const q = <call>;` as the only declaration of a statement directly inside a block. nil is undefined.
func storedDeclaration(call *ast.Node) *storedDeclarationResult {
	node := sharedmisc.OutermostExpression(call)
	declaration := tsx.Parent(node)
	if !ast.IsVariableDeclaration(declaration) || tsx.Unreparse(declaration.Initializer()) != node || !ast.IsIdentifier(declaration.Name()) {
		return nil
	}
	list := tsx.Parent(declaration)
	statement := tsx.Parent(list)
	if !ast.IsVariableDeclarationList(list) ||
		len(list.AsVariableDeclarationList().Declarations.Nodes) != 1 ||
		!coresyntaxast.HasBitFlag(list.Flags, ast.NodeFlagsConst) {
		return nil
	}
	if !ast.IsVariableStatement(statement) {
		return nil
	}
	block := tsx.Parent(statement)
	if ast.IsBlock(block) || ast.IsSourceFile(block) {
		return &storedDeclarationResult{name: declaration.Name(), statement: statement, block: block}
	}
	return nil
}

// builderUseEntry is one element of builderUses: `{ alias, reference, path, use }`.
type builderUseEntry struct {
	alias     *ast.Node
	reference *ast.Node
	path      executionPathKind
	// use is nil when undefined.
	use *builderUseResult
}

func builderUses(name *ast.Node, statement *ast.Node, block *ast.Node, context *model.SecurityRuleContext) []builderUseEntry {
	uses := []builderUseEntry{}
	// `for (const alias of aliases)` visits the aliases added while it runs.
	aliases := []*ast.Node{name}
	known := map[*ast.Node]bool{name: true}
	for position := 0; position < len(aliases); position++ {
		alias := aliases[position]
		for _, reference := range coresyntaxast.ReferencesOf(alias, block, context.Checker) {
			if reference.Pos() < statement.End() {
				continue
			}
			path := executionPath(reference, block)
			if path == executionPathUnreachable {
				continue
			}
			var use *builderUseResult
			if path != executionPathCallback {
				use = builderUse(reference, context)
			}
			if use == nil && clonedFrom(reference) {
				continue
			}
			if use != nil && use.alias != nil && !known[use.alias] {
				known[use.alias] = true
				aliases = append(aliases, use.alias)
			}
			uses = append(uses, builderUseEntry{alias: alias, reference: reference, path: path, use: use})
		}
	}
	jskit.SortStable(uses, func(left builderUseEntry, right builderUseEntry) int {
		return left.reference.Pos() - right.reference.Pos()
	})
	return uses
}

// stepList is the JavaScript array a builder's steps live in: aliases of an uncloned builder share it.
type stepList struct {
	steps []step
}

// storedBuilderSteps is the generator storedBuilderSteps: yield receives each execution's steps, in order. Record each
// execution before applying subsequent mutations. Conditional narrowing is evidence only for the execution attached
// to that chain.
func storedBuilderSteps(call *ast.Node, context *model.SecurityRuleContext, narrowingSteps map[string]bool, yield func(steps []step)) {
	stored := storedDeclaration(call)
	if stored == nil || readQuery(call, context, nil) == nil {
		return
	}
	builders := map[*ast.Node]*stepList{stored.name: {}}
	for _, entry := range builderUses(stored.name, stored.statement, stored.block, context) {
		steps := builders[entry.alias]
		if steps == nil {
			continue
		}
		if entry.use == nil {
			steps.steps = append(steps.steps, step{name: handedOffStep, call: call})
			continue
		}
		use := entry.use
		if use.executed {
			yield(append(append([]step{}, steps.steps...), use.steps...))
		}
		// Only mutations before the first clone affect the original. Other aliases share the same history.
		clone := findIndexOf(use.steps, func(candidate step) bool { return candidate.name == cloneStep })
		if use.alias != nil {
			if clone < 0 {
				builders[use.alias] = steps
			} else {
				builders[use.alias] = &stepList{steps: append(append([]step{}, steps.steps...), use.steps...)}
			}
		}
		mutations := use.steps
		if clone >= 0 {
			mutations = use.steps[:clone]
		}
		for _, mutation := range mutations {
			if entry.path == executionPathDirect {
				steps.steps = append(steps.steps, mutation)
			} else if !narrowingSteps[mutation.name] {
				conditionalStep := mutation
				conditionalStep.conditional = true
				steps.steps = append(steps.steps, conditionalStep)
			}
		}
	}
}
