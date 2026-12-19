// Port of lib/performance/request/server-jsx-code.ts.
package requestsql

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/request"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/requestsources"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// A JSX file usually renders in the browser, but some of its exports run only on the server: Remix and
// React Router loaders and actions, Next.js route handlers and server actions, and Next.js data functions.

var jsxExtension = jsre.MustCompile(`\.[jt]sx$`, "i")
var nextDataFunctions = map[string]bool{"getServerSideProps": true, "getStaticProps": true, "generateMetadata": true}

// isNextDataFunction: `export async function getServerSideProps() {}` or
// `export const getStaticProps = async () => {}`.
func isNextDataFunction(node *ast.Node) bool {
	if ast.IsFunctionDeclaration(node) {
		return node.Name() != nil && nextDataFunctions[node.Name().Text()] && request.HasNamedExportModifier(node)
	}
	if !ast.IsArrowFunction(node) && !ast.IsFunctionExpression(node) {
		return false
	}
	declaration := tsx.Parent(node)
	return ast.IsVariableDeclaration(declaration) && tsx.Unreparse(declaration.Initializer()) == node &&
		ast.IsIdentifier(declaration.Name()) && nextDataFunctions[declaration.Name().Text()] &&
		request.HasNamedExportModifier(declaration)
}

// RunsOnServerInJsxFile: `node` sits in a JSX file without `'use client'`, inside a request handler or a Next.js data
// function.
func RunsOnServerInJsxFile(node *ast.Node) bool {
	sourceFile := ast.GetSourceFileOfNode(node)
	if !jsxExtension.Test(sourceFile.FileName()) || sharedmisc.HasUseClientDirective(sourceFile) {
		return false
	}
	return requestsources.EnclosingRequestHandler(node) != nil || tsx.FindAncestor(node, isNextDataFunction) != nil
}
