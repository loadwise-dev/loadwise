package orm

import (
	"weak"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var hasServicePeer = rule.NewKey[bool]("orm.hasServicePeer")

type peerLineCache = rule.Memo[weak.Pointer[ast.SourceFile], map[int]bool]

var peerLines = rule.NewKey[*peerLineCache]("orm.peerLines")

// Callers can import a service outside this shard's roots. Only a service
// sharing a source line's text with a handler query can affect a visible ID.
func mayReportServicePeer(context *rule.Context) bool {
	return hasServicePeer.InProgram(context.Program, func() bool {
		if context.Program.TS != nil {
			for _, file := range context.Program.TS.SourceFiles() {
				if !file.IsDeclarationFile && len(servicePeerLines(context, file)) != 0 {
					return true
				}
			}
		}
		return false
	})
}

func servicePeerLines(context *rule.Context, file *ast.SourceFile) map[int]bool {
	cache := peerLines.InScan(context.Scan, func() *peerLineCache { return new(peerLineCache) })
	return cache.Get(weak.Make(file), func() map[int]bool { return possibleServiceLines(file) })
}

func possibleServiceLines(file *ast.SourceFile) map[int]bool {
	if names := file.Identifiers; names != nil && names["findMany"] == "" && names["findAll"] == "" &&
		names["find"] == "" && names["findBy"] == "" && names["findAndCount"] == "" && names["findAndCountBy"] == "" {
		return nil
	}
	// The normal reporter counts LF only. Service details override its
	// position with an ECMAScript line. Match both reporters exactly.
	var starts []int
	direct := map[int]bool{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if ast.IsCallExpression(node) && isUnfilteredListCall(node) && requestsources.EnclosingRequestHandler(node) != nil {
			if starts == nil {
				starts = tsx.NewlineStarts(file.Text())
			}
			direct[tsx.LineIndex(starts, tsx.Start(file, callee(node).Name()))] = true
		}
	})
	if len(direct) == 0 {
		return nil
	}
	text := func(line int) string {
		if line >= len(starts) {
			return ""
		}
		end := len(file.Text())
		if line+1 < len(starts) {
			end = starts[line+1]
		}
		return jskit.Trim(file.Text()[starts[line]:end])
	}
	candidates := map[string]bool{}
	for line := range direct {
		candidates[text(line)] = true
	}
	// ReportNode is the method name or the bare Knex callee. Two
	// functions may occupy one line, so count sites, not duplicate lines.
	peers := map[int]bool{}
	tsx.ForEachDescendant(file.AsNode(), func(node *ast.Node) {
		if !ast.IsCallExpression(node) {
			return
		}
		target := callee(node)
		if ast.IsPropertyAccessExpression(target) {
			target = target.Name()
		}
		line := tsx.ECMALine(file, tsx.Start(file, target))
		function := tsx.FindAncestor(tsx.Parent(node), requestsources.IsFunctionLikeDeclaration)
		if function != nil && !requestsources.IsRequestHandler(function) {
			peers[line] = true
		}
	})
	for line := range peers {
		if !candidates[text(line)] {
			delete(peers, line)
		}
	}
	return peers
}
