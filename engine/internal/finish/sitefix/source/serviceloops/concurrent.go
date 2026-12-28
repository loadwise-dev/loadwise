package serviceloops

import (
	"fmt"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix/source/fixkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const concurrentCalls = 5

var (
	migrationSourceRe   = jsre.MustCompile(`(?:^|[\\/])migrations?[\\/]`, "i")
	transactionHandleRe = jsre.MustCompile(`^(?:tx|trx|transaction|manager|entityManager|em|queryRunner|runner|session|connection|conn)$|(?:Manager|Runner|Tx|Transaction|Session)$`, "")
	redisMessageRe      = jsre.MustCompile(` can run (?:a )?Redis commands? while processing an item \(`, "")
	incompleteMsgRe     = jsre.MustCompile(`listed operations may be incomplete|\d more(?:\)|, reached through )`, "")
	backtickLabelRe     = jsre.MustCompile("`([^`]+)`", "")
	transactionNameRe   = jsre.MustCompile(`transaction`, "i")
	overlapSafeCommands = jskit.NewSet("del", "unlink", "get", "mget", "exists", "set", "setex", "expire", "hdel", "hget", "scan")
)

func overlapSafe(finding *jsv.Object) bool {
	message, _ := finding.Get("message").(string)
	if !redisMessageRe.Test(message) || incompleteMsgRe.Test(message) {
		return false
	}
	related := relatedLocations(finding)
	if related == nil {
		return false
	}
	for _, location := range related {
		match := backtickLabelRe.Exec(location.message)
		if match == nil {
			return false
		}
		label, ok := match.Group(1)
		if !ok || !overlapSafeCommands.Has(strings.ToLower(lastSegment(label))) {
			return false
		}
	}
	return true
}

func concurrentFix(input sitefix.Input, call *ast.Node) *sitefix.Result {
	source := input.File.Source
	if jsv.Truthy(input.Finding.Get("contextualReason")) {
		return nil
	}
	if file, ok := input.Finding.Get("file").(string); ok && migrationSourceRe.Test(file) {
		return nil
	}
	if !overlapSafe(input.Finding) {
		return nil
	}
	site := soleLoopSite(call)
	if site == nil || site.loop.Parent == nil || !(ast.IsBlock(site.loop.Parent) || ast.IsSourceFile(site.loop.Parent)) {
		return nil
	}
	loopStart := fixkit.Start(source, site.loop)
	if fixkit.HasCommentBetween(source.Text(), loopStart, site.loop.End()) {
		return nil
	}
	operand := site.awaited.Expression()
	if contains(operand, ast.IsAwaitExpression) {
		return nil
	}
	hasHandle := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if hasHandle {
			return
		}
		if ast.IsIdentifier(node) && !isPropertyName(node) && transactionHandleRe.Test(node.Text()) {
			hasHandle = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(operand)
	if hasHandle {
		return nil
	}
	for current := site.loop.Parent; current != nil; current = current.Parent {
		if !ast.IsFunctionLike(current) {
			continue
		}
		owner := current.Parent
		if owner != nil && ast.IsCallExpression(owner) && transactionNameRe.Test(fixkit.TextOf(source, owner.Expression())) {
			return nil
		}
		break
	}
	items, ok := fixkit.FreshName(source, "pendingItems", nil)
	if !ok {
		return nil
	}
	start, ok := fixkit.FreshName(source, "start", nil)
	if !ok {
		return nil
	}
	limit, ok := fixkit.FreshName(source, "concurrentCalls", nil)
	if !ok {
		return nil
	}
	indentation := fixkit.IndentationAt(source.Text(), loopStart)
	lines := []string{
		fmt.Sprintf("const %s = %d;", limit, concurrentCalls),
		fmt.Sprintf("const %s = Array.from(%s);", items, fixkit.TextOf(source, site.collection)),
		fmt.Sprintf("for (let %s = 0; %s < %s.length; %s += %s) {", start, start, items, start, limit),
		fmt.Sprintf("  await Promise.all(%s.slice(%s, %s + %s).map((%s) => %s));", items, start, start, limit, fixkit.TextOf(source, site.binding), fixkit.TextOf(source, operand)),
		"}",
	}
	name := fixkit.TextOf(source, call.Expression())
	return &sitefix.Result{
		Edits: []sitefix.Edit{{
			Start:   loopStart,
			End:     site.loop.End(),
			NewText: strings.Join(lines, "\n"+indentation),
		}},
		Note: fmt.Sprintf("This does not cut the number of queries: no batch variant could be derived from `%s()`, so a set-based version of it, or one multi-key client call such as Redis `del(...keys)` or `mget(...keys)`, is still the real fix. Meanwhile it runs up to %d calls at once to cut wall time. Calls now overlap and may finish out of order, and when one fails the others of its group still run (later groups do not start). Apply only if the items are independent of each other.", name, concurrentCalls),
	}
}
