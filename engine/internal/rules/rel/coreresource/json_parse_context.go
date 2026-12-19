// Port of lib/performance/collections/json-parse-context.ts.
package coreresource

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/perfmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// The helpers stream-errors.ts shares with this module.
type jsonParseHelpers struct {
	READ_FILE          *jsre.Regexp
	STRING_CONVERSIONS map[string]bool
	MAX_ALIAS_DEPTH    int
	PATH_BUILDERS      map[string]bool
	// localInitializer returns nil where the TS returns undefined.
	localInitializer  func(identifier *ast.Node) *ast.Node
	enclosingFunction func(node *ast.Node) *ast.Node
	isMethodCall      func(node *ast.Node, names map[string]bool) bool
}

type jsonParseContext struct {
	// localManifestReason returns "" where the TS returns undefined.
	localManifestReason   func(node *ast.Node) string
	isCommandCallback     func(node *ast.Node) bool
	isResponseJsonWrapper func(node *ast.Node) bool
}

var projectManifestFile = jsre.MustCompile(`^package\.json$`, "")
var commandRegistrationMethods = map[string]bool{"action": true, "command": true}
var pathSeparator = jsre.MustCompile(`[/\\]`, "")

// lastPathPart is `text.split(/[/\\]/).pop()`.
func lastPathPart(text string) string {
	parts := pathSeparator.Split(text)
	return parts[len(parts)-1]
}

// The helpers are injected by stream-errors.ts, the only caller, which also uses them itself.
func createJsonParseContext(helpers jsonParseHelpers) jsonParseContext {
	READ_FILE := helpers.READ_FILE
	STRING_CONVERSIONS := helpers.STRING_CONVERSIONS
	MAX_ALIAS_DEPTH := helpers.MAX_ALIAS_DEPTH
	PATH_BUILDERS := helpers.PATH_BUILDERS
	localInitializer := helpers.localInitializer
	enclosingFunction := helpers.enclosingFunction
	isMethodCall := helpers.isMethodCall

	// The `readFile` call whose content reaches `node`, following awaits, string conversions and
	// local aliases. Nil where the TS returns undefined.
	var readFileCallOf func(node *ast.Node, depth int) *ast.Node
	readFileCallOf = func(node *ast.Node, depth int) *ast.Node {
		value := sharedmisc.UnwrapExpression(node)
		if ast.IsAwaitExpression(value) {
			return readFileCallOf(tsx.Unreparse(value.Expression()), depth)
		}
		if ast.IsCallExpression(value) {
			name, hasName := coresyntaxast.CalleeName(value, nil)
			if hasName && READ_FILE.Test(name) {
				return value
			}
			if hasName && STRING_CONVERSIONS[name] && ast.IsPropertyAccessExpression(tsx.Unreparse(value.Expression())) {
				return readFileCallOf(tsx.Unreparse(tsx.Unreparse(value.Expression()).Expression()), depth)
			}
			return nil
		}
		if ast.IsIdentifier(value) && depth < MAX_ALIAS_DEPTH {
			initializer := localInitializer(value)
			if initializer == nil {
				return nil
			}
			return readFileCallOf(initializer, depth+1)
		}
		return nil
	}

	// The file name an expression ends in when its last path part is a literal, such as
	// `path.join(dir, "package.json")` or `${dir}/package.json`. "" stands for undefined and for an empty name: the
	// only reader tests it for truthiness and for a `.json` suffix.
	var literalFileName func(node *ast.Node, depth int) string
	literalFileName = func(node *ast.Node, depth int) string {
		value := sharedmisc.UnwrapExpression(node)
		if ast.IsStringLiteralLike(value) {
			return lastPathPart(value.Text())
		}
		if ast.IsTemplateExpression(value) {
			tail := ""
			if spans := value.AsTemplateExpression().TemplateSpans.Nodes; len(spans) > 0 {
				tail = spans[len(spans)-1].AsTemplateSpan().Literal.Text()
			}
			if pathSeparator.Test(tail) {
				return lastPathPart(tail)
			}
		}
		builderName := ""
		hasBuilderName := false
		if ast.IsCallExpression(value) {
			builderName, hasBuilderName = coresyntaxast.CalleeName(value, nil)
		}
		if ast.IsCallExpression(value) && hasBuilderName && PATH_BUILDERS[builderName] && len(tsx.Arguments(value)) > 0 {
			arguments := tsx.Arguments(value)
			return literalFileName(tsx.Unreparse(arguments[len(arguments)-1]), depth)
		}
		if ast.IsIdentifier(value) && depth < MAX_ALIAS_DEPTH {
			initializer := localInitializer(value)
			if initializer == nil {
				return ""
			}
			return literalFileName(initializer, depth+1)
		}
		return ""
	}

	var anchorsAtBundledFolder func(node *ast.Node, depth int) bool
	anchorsAtBundledFolder = func(node *ast.Node, depth int) bool {
		value := sharedmisc.UnwrapExpression(node)
		if perfmisc.IsImportMetaMember(value, "dirname") {
			return true
		}
		if ast.IsIdentifier(value) {
			if value.Text() == "__dirname" {
				return true
			}
			var initializer *ast.Node
			if depth < MAX_ALIAS_DEPTH {
				initializer = localInitializer(value)
			}
			return initializer != nil && anchorsAtBundledFolder(initializer, depth+1)
		}
		if ast.IsTemplateExpression(value) {
			template := value.AsTemplateExpression()
			if template.Head.Text() == "" && len(template.TemplateSpans.Nodes) > 0 {
				return anchorsAtBundledFolder(tsx.Unreparse(template.TemplateSpans.Nodes[0].AsTemplateSpan().Expression), depth)
			}
		}
		if !ast.IsCallExpression(value) {
			return false
		}
		name, hasName := coresyntaxast.CalleeName(value, nil)
		if !hasName || !PATH_BUILDERS[name] {
			return false
		}
		arguments := tsx.Arguments(value)
		if len(arguments) == 0 {
			// `anchorsAtBundledFolder(undefined)` throws in the TS; no caller reaches it with an empty argument list.
			return false
		}
		return anchorsAtBundledFolder(tsx.Unreparse(arguments[0]), depth)
	}

	localManifestReason := func(node *ast.Node) string {
		arguments := tsx.Arguments(node)
		if len(arguments) == 0 {
			return ""
		}
		read := readFileCallOf(tsx.Unreparse(arguments[0]), 0)
		if read == nil {
			return ""
		}
		readArguments := tsx.Arguments(read)
		if len(readArguments) == 0 {
			return ""
		}
		target := tsx.Unreparse(readArguments[0])
		fileName := literalFileName(target, 0)
		if fileName != "" && projectManifestFile.Test(fileName) {
			return "This parse reads the project's own package.json, which is as trustworthy as the code that ships it, so a malformed file is a deployment fault rather than bad input."
		}
		if strings.HasSuffix(fileName, ".json") && anchorsAtBundledFolder(target, 0) {
			return "This parse reads a JSON file bundled next to the code, where only a folder name varies, so a malformed file is a deployment fault rather than bad input."
		}
		return ""
	}

	isCommandCallback := func(node *ast.Node) bool {
		callback := enclosingFunction(node)
		if callback == nil {
			return false
		}
		call := tsx.Parent(callback)
		return call != nil && ast.IsCallExpression(call) &&
			anyNode(tsx.Arguments(call), func(argument *ast.Node) bool { return tsx.Unreparse(argument) == callback }) &&
			isMethodCall(call, commandRegistrationMethods)
	}

	// A `json()` method mirrors `Response.json()`, which rejects on malformed bodies by contract.
	isResponseJsonWrapper := func(node *ast.Node) bool {
		owner := enclosingFunction(node)
		if owner == nil || !ast.IsMethodDeclaration(owner) || owner.Name() == nil {
			return false
		}
		return tsx.Text(ast.GetSourceFileOfNode(owner), owner.Name()) == "json"
	}

	return jsonParseContext{
		localManifestReason:   localManifestReason,
		isCommandCallback:     isCommandCallback,
		isResponseJsonWrapper: isResponseJsonWrapper,
	}
}
