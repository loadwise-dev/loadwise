package requestnode

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const syncCompressionRule = "node-sync-compression-in-async"

func decompressesFetchedBody(call *ast.Node, method string, context *rule.Context) bool {
	switch method {
	case "gunzipSync", "unzipSync", "inflateSync", "inflateRawSync", "brotliDecompressSync", "zstdDecompressSync":
	default:
		return false
	}
	// Options can cap the output. Buffer.from offsets and lengths can also
	// restrict the bytes processed to a small portion of the response.
	args := tsx.Arguments(call)
	if len(args) != 1 || ast.IsOptionalChain(call) {
		return false
	}
	response := wholeResponseReceiver(args[0], context.Checker)
	if response == nil || !ast.IsIdentifier(response) {
		return false
	}
	source := sharedmisc.ConstInitializer(response, context.Checker)
	if source == nil || !ast.IsAwaitExpression(source) || !fetchesWholeBody(source.Expression(), context.Checker) {
		return false
	}
	owner := asyncOwner(call)
	return owner != nil && tsx.FindAncestor(source, ast.IsFunctionLike) == owner &&
		onlyChecksStatus(response, source, owner, context.Checker) && HotPathOf(context, call).Rank == "request"
}

func wholeResponseReceiver(input *ast.Node, typeChecker *checker.Checker) *ast.Node {
	value := sharedmisc.UnwrapExpression(input)
	if ast.IsCallExpression(value) {
		callee := blockingCallee(value)
		if !ast.IsPropertyAccessExpression(callee) || callee.Name().Text() != "from" || len(tsx.Arguments(value)) != 1 ||
			!coresyntaxast.IsUnshadowedGlobal(callee.Expression(), "Buffer", typeChecker) {
			return nil
		}
		value = sharedmisc.UnwrapExpression(tsx.Arguments(value)[0])
	}
	if !ast.IsAwaitExpression(value) {
		return nil
	}
	read := sharedmisc.UnwrapExpression(value.Expression())
	if !ast.IsCallExpression(read) || ast.IsOptionalChain(read) || len(tsx.Arguments(read)) != 0 {
		return nil
	}
	member := blockingCallee(read)
	if !ast.IsPropertyAccessExpression(member) || member.Name().Text() != "arrayBuffer" {
		return nil
	}
	return member.Expression()
}

func fetchesWholeBody(source *ast.Node, typeChecker *checker.Checker) bool {
	request := sharedmisc.UnwrapExpression(source)
	if !ast.IsCallExpression(request) || ast.IsOptionalChain(request) ||
		!coresyntaxast.IsUnshadowedGlobal(blockingCallee(request), "fetch", typeChecker) {
		return false
	}
	args := tsx.Arguments(request)
	if len(args) == 0 || len(args) > 2 || !httpAddress(args[0]) {
		return false
	}
	// A range header can request just a few bytes.
	if len(args) == 1 {
		return true
	}
	if !ast.IsObjectLiteralExpression(args[1]) {
		return false
	}
	for _, option := range args[1].Properties() {
		if !ast.IsPropertyAssignment(option) {
			return false
		}
		name, _ := coresyntaxast.StaticPropertyName(option.Name(), nil)
		if name != "signal" && name != "cache" {
			return false
		}
	}
	return true
}

func httpAddress(input *ast.Node) bool {
	address := sharedmisc.UnwrapExpression(input)
	if ast.IsTemplateExpression(address) {
		address = address.AsTemplateExpression().Head
	} else if !ast.IsStringLiteralLike(address) {
		return false
	}
	return strings.HasPrefix(address.Text(), "https://") || strings.HasPrefix(address.Text(), "http://")
}

// Status checks do not bound the response. A header check or a helper
// receiving the response could enforce a size limit or replace the body.
func onlyChecksStatus(response, source, owner *ast.Node, typeChecker *checker.Checker) bool {
	declaration := tsx.Parent(sharedmisc.OutermostExpression(source))
	if declaration == nil || !ast.IsVariableDeclaration(declaration) || !ast.IsIdentifier(declaration.Name()) {
		return false
	}
	for _, reference := range coresyntaxast.ReferencesOf(declaration.Name(), owner, typeChecker) {
		// A hoisted helper can inspect the response before decompression
		// even if its declaration follows the arrayBuffer call.
		if reference == response || (reference.Pos() > response.Pos() && tsx.FindAncestor(reference, ast.IsFunctionLike) == owner) {
			continue
		}
		member := tsx.Parent(reference)
		if !ast.IsPropertyAccessExpression(member) || (member.Name().Text() != "ok" && member.Name().Text() != "status") {
			return false
		}
	}
	return true
}
