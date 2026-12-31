// Helpers that read dynamic import specifiers, worker and URL module references, and constant
// paths.
package architecture

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func BindingNames(name *ast.Node) []*ast.Node {
	if ast.IsIdentifier(name) {
		return []*ast.Node{name}
	}
	names := []*ast.Node{}
	for _, element := range name.Elements() {
		// TypeScript-Go represents a hole in an array pattern as an unnamed binding element.
		if ast.IsOmittedExpression(element) || element.Name() == nil {
			continue
		}
		names = append(names, BindingNames(element.Name())...)
	}
	return names
}

// UrlModule is `new URL(...)` naming a module file, with the relative literals it holds.
type UrlModule struct {
	UrlConstructor *ast.Node
	Literals       []*ast.Node
}

// parametersOf is `scope.parameters` of a function-like scope.
func parametersOf(scope *ast.Node) []*ast.Node {
	functionLike := scope.FunctionLikeData()
	if functionLike == nil || functionLike.Parameters == nil {
		return nil
	}
	return tsx.Parameters(scope)
}

// The initializer of the `const` an identifier names in an enclosing block, so `import(mainPath)`
// reads like the path it was built from. A parameter or another variable of the same name in
// between shadows it. Nil when the TS returns undefined.
func moduleUsageConstInitializer(identifier *ast.Node) *ast.Node {
	named := func(name *ast.Node) bool {
		return anyNode(BindingNames(name), func(binding *ast.Node) bool { return binding.Text() == identifier.Text() })
	}
	for scope := identifier.Parent; scope != nil; scope = scope.Parent {
		if ast.IsFunctionLike(scope) && anyNode(parametersOf(scope), func(parameter *ast.Node) bool { return named(parameter.Name()) }) {
			return nil
		}
		if !ast.IsBlock(scope) && !ast.IsSourceFile(scope) {
			continue
		}
		for _, statement := range tsx.Statements(scope) {
			if !ast.IsVariableStatement(statement) {
				continue
			}
			list := statement.AsVariableStatement().DeclarationList
			declaration := firstNamedDeclaration(list, named)
			if declaration == nil {
				continue
			}
			constant := list.LoadFlags() & ast.NodeFlagsConst
			if constant == 0 || !ast.IsIdentifier(declaration.Name()) || declaration.Initializer() == nil {
				return nil
			}
			return skipOuter(declaration.Initializer())
		}
	}
	return nil
}

// firstNamedDeclaration is the first declaration of the list whose name matches, or nil.
func firstNamedDeclaration(list *ast.Node, named func(name *ast.Node) bool) *ast.Node {
	for _, item := range list.AsVariableDeclarationList().Declarations.Nodes {
		if named(item.Name()) {
			return item
		}
	}
	return nil
}

func ResolvedPath(argument *ast.Node) *ast.Node {
	if ast.IsIdentifier(argument) {
		if initializer := moduleUsageConstInitializer(argument); initializer != nil {
			return initializer
		}
	}
	return argument
}

func isTemporaryDirectoryCall(expression *ast.Node) bool {
	if !ast.IsCallExpression(expression) {
		return false
	}
	callee := tsx.Unreparse(expression.Expression())
	name := callee
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	}
	return ast.IsIdentifier(name) && name.Text() == "tmpdir"
}

// `${os.tmpdir()}/x.mjs` and path.join(os.tmpdir(), 'x.mjs') name a file the process wrote outside
// the project.
func StartsInTemporaryDirectory(argument *ast.Node) bool {
	if ast.IsTemplateExpression(argument) {
		template := argument.AsTemplateExpression()
		firstSpan := template.TemplateSpans.Nodes[0]
		return template.Head.Text() == "" && isTemporaryDirectoryCall(skipOuter(firstSpan.Expression()))
	}
	if !ast.IsCallExpression(argument) || !ast.IsPropertyAccessExpression(tsx.Unreparse(argument.Expression())) {
		return false
	}
	arguments := tsx.Arguments(argument)
	methodName := tsx.Unreparse(argument.Expression()).Name().Text()
	return (methodName == "join" || methodName == "resolve") && len(arguments) > 0 && isTemporaryDirectoryCall(arguments[0])
}

func IsAbsoluteSpecifierHead(head string) bool {
	return hasASCIIPrefixFold(head, "file:") || nodepath.Posix.IsAbsolute(head) || nodepath.Win32.IsAbsolute(head)
}

// hasASCIIPrefixFold is `/^prefix/i.test(text)` for an ASCII prefix.
func hasASCIIPrefixFold(text string, prefix string) bool {
	return len(text) >= len(prefix) && strings.EqualFold(text[:len(prefix)], prefix) && jskit.IsASCII(text[:len(prefix)])
}

// The literal text a dynamic specifier starts with: `./locales/${name}` and './locales/' + name
// both give './locales/'.
func SpecifierHead(argument *ast.Node) string {
	if ast.IsTemplateExpression(argument) {
		return argument.AsTemplateExpression().Head.Text()
	}
	if !ast.IsBinaryExpression(argument) || argument.AsBinaryExpression().OperatorToken.Kind != ast.KindPlusToken {
		return ""
	}
	binary := argument.AsBinaryExpression()
	if ast.IsStringLiteralLike(binary.Left) {
		return binary.Left.Text()
	}
	// Longer concatenations associate to the left. Recover absolute prefixes while preserving the
	// conservative handling of other paths in a chain.
	left := skipOuter(binary.Left)
	for ast.IsBinaryExpression(left) && left.AsBinaryExpression().OperatorToken.Kind == ast.KindPlusToken {
		left = skipOuter(left.AsBinaryExpression().Left)
	}
	head := ""
	if ast.IsStringLiteralLike(left) {
		head = left.Text()
	} else if ast.IsTemplateExpression(left) {
		head = left.AsTemplateExpression().Head.Text()
	}
	if IsAbsoluteSpecifierHead(head) {
		return head
	}
	return ""
}

var loaderBindingNames = map[string]bool{"URL": true, "Worker": true, "require": true, "module": true, "exports": true, "__filename": true}

// bindingsBySource is the TS WeakMap of the same name. Its value is a pure function of the source file, so a memo
// stands in for it. A scope the TS records as `undefined` can never be met walking parents, so it is not kept.
var bindingsBySource rule.Memo[*ast.SourceFile, map[string]map[*ast.Node]bool]

// A relative literal, or a const or conditional choosing between relative literals.
// Go's regexp is enough: the pattern has only escaped dots.
var relativeLiteralPattern = regexp.MustCompile(`^\.\.?/`)

// relativeLiterals: followConstant is the TS default parameter (true). Nil when the TS returns undefined.
func relativeLiterals(expression *ast.Node, followConstant bool) []*ast.Node {
	target := expression
	if followConstant {
		target = ResolvedPath(expression)
	}
	if ast.IsStringLiteralLike(target) {
		if relativeLiteralPattern.MatchString(target.Text()) {
			return []*ast.Node{target}
		}
		return nil
	}
	if !ast.IsConditionalExpression(target) {
		return nil
	}
	conditional := target.AsConditionalExpression()
	whenTrue := relativeLiterals(skipOuter(conditional.WhenTrue), false)
	whenFalse := relativeLiterals(skipOuter(conditional.WhenFalse), false)
	if whenTrue == nil || whenFalse == nil {
		return nil
	}
	return append(append([]*ast.Node{}, whenTrue...), whenFalse...)
}

// ModuleUsageDynamicUrlModule is urlModule; nil when the TS returns undefined.
// `new URL('./job.mjs', import.meta.url)` names a module file beside this one, whether a Worker,
// tsImport or a loader receives it.
func ModuleUsageDynamicUrlModule(node *ast.Node) *UrlModule {
	urlConstructor := skipOuter(node.Expression())
	arguments := tsx.Arguments(node)
	if !ast.IsIdentifier(urlConstructor) || urlConstructor.Text() != "URL" || node.ArgumentList() == nil || len(arguments) != 2 {
		return nil
	}
	specifier, base := skipOuter(arguments[0]), skipOuter(arguments[1])
	if !maintanalysis.IsImportMetaUrl(base) {
		return nil
	}
	literals := relativeLiterals(specifier, true)
	if literals == nil {
		return nil
	}
	return &UrlModule{UrlConstructor: urlConstructor, Literals: literals}
}

var metaUrlLoaders = map[string]bool{"tsImport": true, "register": true}

// MetaUrlLoad returns nil when the TS returns undefined.
// tsx's `tsImport('./x.ts', import.meta.url)` and node:module's `register('./hooks.mjs',
// import.meta.url)` load a module.
func MetaUrlLoad(node *ast.Node) *ast.Node {
	callee := tsx.Unreparse(node.Expression())
	name := callee
	if ast.IsPropertyAccessExpression(callee) {
		name = callee.Name()
	}
	arguments := tsx.Arguments(node)
	if !ast.IsIdentifier(name) || !metaUrlLoaders[name.Text()] || len(arguments) < 2 {
		return nil
	}
	specifier, base := skipOuter(arguments[0]), skipOuter(arguments[1])
	if ast.IsStringLiteralLike(specifier) && relativeLiteralPattern.MatchString(specifier.Text()) && maintanalysis.IsImportMetaUrl(base) {
		return specifier
	}
	return nil
}

// The literal segments of `path.join(import.meta.dirname, 'a', 'b.js')` or `path.resolve(...)`, a path in the
// current file's folder.
func isCurrentDirname(node *ast.Node) bool {
	if ast.IsIdentifier(node) {
		return node.Text() == "__dirname"
	}
	return ast.IsPropertyAccessExpression(node) &&
		node.Name().Text() == "dirname" &&
		ast.IsMetaProperty(tsx.Unreparse(node.Expression())) &&
		tsx.Unreparse(node.Expression()).AsMetaProperty().KeywordToken == ast.KindImportKeyword
}

// besideCurrentFile returns nil when the TS returns undefined.
func besideCurrentFile(pathCall *ast.Node) []*ast.Node {
	if !ast.IsCallExpression(pathCall) || !ast.IsPropertyAccessExpression(tsx.Unreparse(pathCall.Expression())) {
		return nil
	}
	method := tsx.Unreparse(pathCall.Expression())
	methodExpression := tsx.Unreparse(method.Expression())
	methodName := method.Name().Text()
	if !ast.IsIdentifier(methodExpression) || (methodName != "join" && methodName != "resolve") {
		return nil
	}
	arguments := []*ast.Node{}
	for _, argument := range tsx.Arguments(pathCall) {
		arguments = append(arguments, skipOuter(argument))
	}
	if len(arguments) == 0 {
		return nil
	}
	base, parts := arguments[0], arguments[1:]
	if !isCurrentDirname(base) || len(parts) == 0 {
		return nil
	}
	for _, part := range parts {
		if !ast.IsStringLiteralLike(part) || nodepath.Posix.IsAbsolute(part.Text()) {
			return nil
		}
	}
	return parts
}

// WorkerModule is the anonymous { literal, specifier } object nodeWorkerModule returns.
type WorkerModule struct {
	Literal   *ast.Node
	Specifier string
}

// NodeWorkerModule returns nil when the TS returns undefined.
// Node's `new Worker(path.join(import.meta.dirname, 'job.js'))` names its module relative to the current
// file's folder.
func NodeWorkerModule(node *ast.Node) *WorkerModule {
	workerConstructor := skipOuter(node.Expression())
	if !ast.IsIdentifier(workerConstructor) || workerConstructor.Text() != "Worker" {
		return nil
	}
	arguments := tsx.Arguments(node)
	if len(arguments) == 0 {
		return nil
	}
	parts := besideCurrentFile(skipOuter(arguments[0]))
	if parts == nil {
		return nil
	}
	segments := []string{}
	for _, part := range parts {
		segments = append(segments, system.NormalizeSlashes(part.Text()))
	}
	relative := nodepath.Posix.Join(segments...)
	literal := parts[len(parts)-1]
	specifier := relative
	if !strings.HasPrefix(relative, ".") {
		specifier = "./" + relative
	}
	return &WorkerModule{Literal: literal, Specifier: specifier}
}

func loaderBindingScopes(sourceFile *ast.SourceFile) map[string]map[*ast.Node]bool {
	return bindingsBySource.Get(sourceFile, func() map[string]map[*ast.Node]bool {
		scopes := map[string]map[*ast.Node]bool{}
		maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
			if !ast.IsIdentifier(node) || !loaderBindingNames[node.Text()] || !IntroducesBinding(node) {
				return
			}
			// A declared webpack global supplies types without replacing the runtime loader.
			if node.Text() == "require" && tsx.FindAncestor(node, func(parent *ast.Node) bool {
				return tsx.HasModifier(parent, ast.KindDeclareKeyword)
			}) != nil {
				return
			}
			bindings := scopes[node.Text()]
			if bindings == nil {
				bindings = map[*ast.Node]bool{}
				scopes[node.Text()] = bindings
			}
			bindings[BindingScope(node)] = true
		})
		return scopes
	})
}

func IsLoaderShadowed(identifier *ast.Node) bool {
	bindings := loaderBindingScopes(ast.GetSourceFileOfNode(identifier))[identifier.Text()]
	if bindings == nil {
		return false
	}
	for scope := identifier.Parent; scope != nil; scope = scope.Parent {
		if bindings[scope] {
			return true
		}
	}
	return false
}

func NumericConstant(expression *ast.Node) bool {
	if ast.IsNumericLiteral(expression) {
		return true
	}
	if ast.IsParenthesizedExpression(expression) {
		return NumericConstant(tsx.Unreparse(expression.Expression()))
	}
	if !ast.IsBinaryExpression(expression) {
		return false
	}
	binary := expression.AsBinaryExpression()
	return binary.OperatorToken.Kind == ast.KindAsteriskToken && NumericConstant(binary.Left) && NumericConstant(binary.Right)
}
