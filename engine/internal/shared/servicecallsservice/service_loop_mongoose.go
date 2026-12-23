package servicecallsservice

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/queryloopsquery"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var mongooseQueryMethods = jskit.NewSet(
	"find", "findOne", "findById", "updateOne", "updateMany", "deleteOne", "deleteMany", "findOneAndUpdate", "findByIdAndUpdate",
)
var mongooseQuerySteps = jskit.NewSet("lean", "read", "limit", "skip", "sort", "select", "session", "populate", "where")

// ExecutedMongooseQuery recognizes project-declared models without installed types. Merely constructing
// a Mongoose query does not send it to the database.
func ExecutedMongooseQuery(fileSystem vfs.FS, call, access *ast.Node, typeChecker *checker.Checker) bool {
	if !mongooseQueryMethods.Has(access.Name().Text()) {
		return false
	}
	receiver := tsx.Unreparse(access.Expression())
	if !ast.IsPropertyAccessExpression(receiver) || receiver.Expression().Kind != ast.KindThisKeyword {
		return false
	}
	fallback := perfanalysis.ModelFallback(fileSystem, access, typeChecker)
	if fallback == nil || fallback.Orm != model.ModelFamilyMongoose {
		return false
	}
	next := queryloopsquery.ChainedMethod(call)
	for next != nil && mongooseQuerySteps.Has(next.Expression().Name().Text()) {
		call = next
		next = queryloopsquery.ChainedMethod(call)
	}
	if executesQuery(call, typeChecker) {
		return true
	}
	declaration := tsx.Parent(sharedmisc.OutermostExpression(call))
	return storedQueryExecuted(declaration, typeChecker)
}

func storedQueryExecuted(declaration *ast.Node, typeChecker *checker.Checker) bool {
	if !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	body := tsx.FindAncestor(declaration, queryScope)
	if body == nil {
		return false
	}
	for _, use := range coresyntaxast.ReferencesOf(declaration.Name(), body, typeChecker) {
		if use.Pos() < declaration.End() {
			continue
		}
		if ast.IsAssignmentTarget(use) {
			// An optional modifier can leave the original query intact on the fall-through path.
			if !optionalQueryWrite(use, body) {
				return false
			}
			continue
		}
		if tsx.FindAncestor(use, queryScope) == body && executesQuery(use, typeChecker) {
			return true
		}
	}
	return false
}

func optionalQueryWrite(use, body *ast.Node) bool {
	branch := tsx.FindAncestor(use, ast.IsIfStatement)
	if branch == nil || branch.Parent != body {
		return false
	}
	condition := branch.AsIfStatement()
	return condition.ElseStatement == nil && use.Pos() >= condition.ThenStatement.Pos()
}

func queryScope(node *ast.Node) bool {
	return ast.IsBlock(node) || ast.IsFunctionLike(node) || ast.IsIfStatement(node)
}

func executesQuery(value *ast.Node, typeChecker *checker.Checker) bool {
	next := queryloopsquery.ChainedMethod(value)
	return next != nil && next.Expression().Name().Text() == "exec" || queryloopsquery.ConsumesLazyQuery(value, typeChecker)
}
