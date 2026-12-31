package ormdrizzle

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/seccore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// Code here runs once by hand or at deploy time, so no second run competes with it.
	oneOffPath = jsre.MustCompile(`(?:^|/)(?:seeds?|seeders?|migrations?|scripts?|prisma)(?:/|\.[cm]?[jt]s$)`, "i")
	// A lock helper around the pair serializes it even though no constraint does.
	lockHelper = jsre.MustCompile(`(?:lock|mutex|semaphore)[a-z]*\s*\(`, "i")
	// A model hook runs once for the row it was fired for.
	modelHook = jsre.MustCompile(`^(?:After|Before)[A-Z]`, "")
)

func runsOnce(context *rule.Context) bool {
	fileName := context.FileName()
	return seccore.IsTestSource(context.FS(), context.Scan.CurrentDirectory, fileName) ||
		oneOffPath.Test(sharedmisc.WorkspaceScopedPath(context.FS(), fileName, nil))
}

func isModelHook(owner *ast.Node) bool {
	for _, decorator := range perfanalysis.DecoratorsOf(owner) {
		if call := perfanalysis.DecoratorCall(decorator); call != nil && modelHook.Test(call.Name) {
			return true
		}
	}
	return false
}

// provenRace is confirmed only for Prisma, whose schema lists every constraint: an ordering lookup picks the newest of
// several rows rather than claiming there is one, so it proves nothing.
func provenRace(lookup *lookupSite, creation *creationSite, verdict uniquenessVerdict, context *rule.Context) *rule.Object {
	if creation.library != libraryPrisma || verdict.reason != "" || lookup.table == nil ||
		optionProperty(firstArgument(lookup.call), "orderBy") != nil ||
		migrationEnforcesUnique(lookup.table, lookup.fields.Keys(), context) || runsOnce(context) {
		return nil
	}
	owner := tsx.FindAncestor(lookup.call, ast.IsFunctionLike)
	outer := outermostFunction(lookup.call)
	if isModelHook(owner) || lockHelper.Test(codeWithoutComments(ast.GetSourceFileOfNode(outer), outer)) {
		return nil
	}
	return rule.NewObject().
		Set("confidence", "confirmed").
		Set("confidenceReason", evidence.UnguardedCreate)
}

// mayProveRace is the syntax a proof needs, checked before any type is looked up.
func mayProveRace(call *ast.Node) bool {
	callee := tsx.Unreparse(call.Expression())
	return ast.IsPropertyAccessExpression(callee) && callee.Name().Text() == "create"
}
