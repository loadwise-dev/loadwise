package migrations

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/pgquery"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Port of extract-code.ts: syntax-only extraction from TypeORM, Knex, Sequelize and MikroORM migration modules. The
// receiver of a call is recognized by its name, and only the `up` direction is read.

const maxHelperDepth = 3

// maxHelperWork: each call re-reads its helper's body, so work grows as calls per helper to the power of the depth.
// Past this many helper expansions plus operations read inside helpers, the rest of the file's helper calls are not
// expanded.
const maxHelperWork = 5_000

type helperBudget struct {
	remaining int
	exhausted bool
}

// unitContext is UnitContext: what the extractor knows about the file, and while reading one `up` function or
// helper, which parameter is the runner and what helper names mean.
type unitContext struct {
	source                *codeSource
	fileName              string
	dialect               string
	framework             string
	budget                *helperBudget
	directlyCalledHelpers map[*ast.Node]bool
	firstParameter        string
	hasFirstParameter     bool
	bindings              map[string]helperBinding
}

type codeScope struct {
	owner       *ast.Node
	helpers     []*ast.Node
	transaction transactionScopes
}

type extractedUnit struct {
	inTransaction bool
	operations    []*migrationOperation
}

type codeExtraction struct {
	framework        string
	units            []extractedUnit
	helpersTruncated bool
}

// sameFileHelper: `this.helper(...)` resolves to a method of the migration class; `helper(...)` to a function
// declared in the file.
func sameFileHelper(call *ast.Node, owner *ast.Node) *ast.Node {
	callee := unwrapExpression(call.Expression())
	if name, ok := identifierText(callee); ok {
		if declared := findDeclaration(call, name); isFunctionLike(declared) {
			return declared
		}
		return nil
	}
	if callee.Kind != ast.KindPropertyAccessExpression || callee.Expression().Kind != ast.KindThisKeyword {
		return nil
	}
	if owner == nil || !ast.IsClassLike(owner) {
		return nil
	}
	name := callee.AsPropertyAccessExpression().Name().Text()
	for _, member := range owner.Members() {
		if !hasPropertyName(member, name) {
			continue
		}
		if member.Kind == ast.KindMethodDeclaration {
			return member
		}
		if member.Kind == ast.KindPropertyDeclaration && isFunctionLike(member.Initializer()) {
			return member.Initializer()
		}
	}
	return nil
}

// helperBindings binds the helper's parameters to the call-site arguments, read in the caller's bindings.
func helperBindings(helper *ast.Node, call *ast.Node, bindings map[string]helperBinding) map[string]helperBinding {
	bound := map[string]helperBinding{}
	for index, parameter := range tsx.Parameters(helper) {
		if name, ok := identifierText(parameter.Name()); ok {
			bound[name] = helperBinding{node: argumentAt(call, index), bindings: bindings}
		}
	}
	return bound
}

// helperRunnerParameter is the helper parameter that receives the migration's runner (`queryRunner`, `knex`, ...).
func helperRunnerParameter(helper *ast.Node, call *ast.Node, context *unitContext) (string, bool) {
	for index, argument := range call.Arguments() {
		if !context.hasFirstParameter || context.source.nodeText(unwrapExpression(argument)) != context.firstParameter {
			continue
		}
		if parameters := tsx.Parameters(helper); index < len(parameters) {
			return context.source.nodeText(parameters[index].Name()), true
		}
		return "", false
	}
	return context.firstParameter, context.hasFirstParameter
}

// directlyCalledHelpers: local helpers are expanded at their calls, where the runner and SQL arguments are known. A
// callback passed by reference only has its declaration to inspect, so those bodies are walked in place.
func directlyCalledHelpers(source *ast.Node) map[*ast.Node]bool {
	helpers := map[*ast.Node]bool{}
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if node.Kind == ast.KindCallExpression && unwrapExpression(node.Expression()).Kind == ast.KindIdentifier {
			if helper := sameFileHelper(node, nil); helper != nil {
				helpers[helper] = true
			}
		}
		forEachChild(node, visit)
	}
	visit(source)
	return helpers
}

func helperCallOperations(call *ast.Node, context *unitContext, scope codeScope) ([]*migrationOperation, error) {
	if len(scope.helpers) > maxHelperDepth {
		return nil, nil
	}
	helper := sameFileHelper(call, scope.owner)
	if helper == nil || helper.Body() == nil || slices.Contains(scope.helpers, helper) {
		return nil, nil
	}
	if context.budget.remaining <= 0 {
		context.budget.exhausted = true
		return nil, nil
	}
	context.budget.remaining--
	helperContext := *context
	helperContext.firstParameter, helperContext.hasFirstParameter = helperRunnerParameter(helper, call, context)
	helperContext.bindings = helperBindings(helper, call, context.bindings)
	helperScope := scope
	helperScope.helpers = append(slices.Clone(scope.helpers), helper)
	operations, err := functionOperations(helper, &helperContext, helperScope)
	if err != nil {
		return nil, err
	}
	// Each operation is reported at the call, so every call (and its table) gets its own line.
	position := context.source.positionOf(call)
	for index, operation := range operations {
		moved := *operation
		moved.place(position)
		operations[index] = &moved
	}
	return operations, nil
}

func functionOperations(fn *ast.Node, context *unitContext, scope codeScope) ([]*migrationOperation, error) {
	source := context.source
	operations := []*migrationOperation{}
	var failure error
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if failure != nil || context.directlyCalledHelpers[node] {
			return
		}
		if node.Kind != ast.KindCallExpression {
			forEachChild(node, visit)
			return
		}
		parts := calleeParts(node)
		transaction := scope.transaction
		if found := source.transactionCallbackScope(node, fn, context.framework); found != nil {
			transaction = *found
		}
		if parts != nil {
			receiverText := source.nodeText(parts.receiver)
			var found []*migrationOperation
			if isRawSQLCall(parts.method, receiverText, context) {
				found, failure = source.rawSQLOperations(node, context)
				if failure != nil {
					return
				}
			} else {
				found = source.builderOperations(node, parts.method, receiverText, context)
			}
			if len(found) > 0 {
				// The receiver of a chained builder call (`schema.createTable(...).alterTable(...)`) runs first.
				// Arguments, including Knex alterTable callbacks, were already read with their call.
				visit(parts.receiver)
				if len(scope.helpers) > 1 {
					context.budget.remaining -= len(found)
				}
				for _, operation := range found {
					operation.File = context.fileName
					operation.ExplicitTransaction = transaction.scope.set
					operation.TransactionScope = transaction.scope
					operation.TransactionConnectionScope = transaction.connection
					operation.TransactionAncestorScopes = transaction.ancestors
					operations = append(operations, operation)
				}
				return
			}
		}
		helperScope := scope
		helperScope.transaction = transaction
		helperOperations, err := helperCallOperations(node, context, helperScope)
		if err != nil {
			failure = err
			return
		}
		if len(helperOperations) > 0 {
			forEachChild(node, visit)
			operations = append(operations, helperOperations...)
			return
		}
		forEachChild(node, visit)
	}
	if body := fn.Body(); body != nil {
		visit(body)
	}
	return operations, failure
}

func upFunctionOperations(upFunction *ast.Node, owner *ast.Node, context *unitContext) ([]*migrationOperation, error) {
	if !isFunctionLike(upFunction) {
		return []*migrationOperation{}, nil
	}
	upContext := *context
	if parameters := tsx.Parameters(upFunction); len(parameters) > 0 {
		upContext.firstParameter, upContext.hasFirstParameter = context.source.nodeText(parameters[0].Name()), true
	}
	upContext.bindings = map[string]helperBinding{}
	return functionOperations(upFunction, &upContext, codeScope{owner: owner, helpers: []*ast.Node{upFunction}})
}

// extractCodeFile returns the framework of a migration module and the operations of each of its `up` functions.
func extractCodeFile(text string, fileName string, dialect string) (*codeExtraction, error) {
	if dialect == "postgres" {
		if err := pgquery.Load(); err != nil {
			return nil, rule.Unsupported("the PostgreSQL parser does not load: %v", err)
		}
	}
	sourceFile := parseMigrationModule(fileName, text)
	source := &codeSource{file: sourceFile, text: newSourceText(sourceFile.Text())}
	framework := detectFramework(text)
	context := &unitContext{
		source:                source,
		fileName:              fileName,
		dialect:               dialect,
		framework:             framework,
		budget:                &helperBudget{remaining: maxHelperWork},
		directlyCalledHelpers: directlyCalledHelpers(sourceFile.AsNode()),
	}
	units := []extractedUnit{}
	for _, up := range findUpFunctions(sourceFile) {
		inTransaction := defaultTransaction(framework, up.owner, sourceFile)
		operations, err := upFunctionOperations(up.fn, up.owner, context)
		if err != nil {
			return nil, err
		}
		units = append(units, extractedUnit{inTransaction: inTransaction, operations: operations})
	}
	return &codeExtraction{framework: framework, units: units, helpersTruncated: context.budget.exhausted}, nil
}

// definesUpFunction: helper modules kept next to migrations (shared SQL, support utilities) define no `up` and are
// not migrations.
func definesUpFunction(text string, fileName string) bool {
	return len(findUpFunctions(parseMigrationModule(fileName, text))) > 0
}
