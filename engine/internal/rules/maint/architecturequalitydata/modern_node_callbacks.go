package architecturequalitydata

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/architecture"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/maintanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Callback APIs with a promise form, keyed by module. `fs.exists` is left to deprecated-node-api.
// child_process `exec`/`execFile` are left out: callers often use the callback to read output of a
// failed command, which the promisified form only gives through the rejection.
var callbackMembers = map[string]map[string]bool{
	"fs": {
		"access": true, "appendFile": true, "chmod": true, "chown": true, "copyFile": true, "cp": true, "lstat": true,
		"mkdir": true, "mkdtemp": true, "readFile": true, "readdir": true, "readlink": true, "realpath": true,
		"rename": true, "rm": true, "rmdir": true, "stat": true, "symlink": true, "truncate": true, "unlink": true,
		"utimes": true, "writeFile": true,
	},
	"dns": {
		"lookup": true, "resolve": true, "resolve4": true, "resolve6": true, "resolveCname": true, "resolveMx": true,
		"resolveNs": true, "resolveSrv": true, "resolveTxt": true, "reverse": true,
	},
	"crypto": {"generateKeyPair": true, "pbkdf2": true, "randomBytes": true, "scrypt": true},
	"zlib": {
		"brotliCompress": true, "brotliDecompress": true, "deflate": true, "deflateRaw": true, "gunzip": true,
		"gzip": true, "inflate": true, "unzip": true,
	},
}

var promiseModuleFor = map[string]string{"fs": "node:fs/promises", "dns": "node:dns/promises"}

// A file that names none of the modules as a string cannot import them.
var (
	watchedModuleLiteral = jsre.MustCompile("['\"`](?:node:)?(?:fs|dns|crypto|zlib)['\"`]", "")
	watchedModule        = jsre.MustCompile(`^(?:node:)?(?:fs|dns|crypto|zlib)$`, "")
)

// watchedMemberNames is the union of the member sets of callbackMembers (a pure membership test).
func watchedMemberNames(name string) bool {
	for _, members := range callbackMembers {
		if members[name] {
			return true
		}
	}
	return false
}

func isWatchedSpecifier(node *ast.Node) bool {
	return node != nil && ast.IsStringLiteralLike(node) && watchedModule.Test(node.Text())
}

func requiresWatchedModule(node *ast.Node) bool {
	if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "require" {
		return isWatchedSpecifier(firstArgumentAt(tsx.Arguments(node), 0))
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return requiresWatchedModule(child) })
}

// Local names an import or require of a watched module binds in this file.
func watchedBindingNames(sourceFile *ast.SourceFile) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if ast.IsImportDeclaration(node) && isWatchedSpecifier(node.AsImportDeclaration().ModuleSpecifier) {
			clause := node.AsImportDeclaration().ImportClause
			if clause != nil && clause.Name() != nil {
				names.Add(clause.Name().Text())
			}
			var named *ast.Node
			if clause != nil {
				named = clause.AsImportClause().NamedBindings
			}
			if named != nil && ast.IsNamespaceImport(named) {
				names.Add(named.Name().Text())
			}
			if named != nil && ast.IsNamedImports(named) {
				for _, element := range named.Elements() {
					names.Add(element.Name().Text())
				}
			}
		} else if ast.IsImportEqualsDeclaration(node) &&
			ast.IsExternalModuleReference(node.AsImportEqualsDeclaration().ModuleReference) &&
			isWatchedSpecifier(node.AsImportEqualsDeclaration().ModuleReference.Expression()) {
			names.Add(node.Name().Text())
		} else if ast.IsVariableDeclaration(node) && node.Initializer() != nil && requiresWatchedModule(node.Initializer()) {
			for _, binding := range architecture.BindingNames(node.Name()) {
				names.Add(binding.Text())
			}
		}
	})
	return names
}

// A cheap syntactic gate before building a type checker: `it('x', () => {})` names no watched API.
func mayNameWatchedApi(callee *ast.Node, boundNames func() *jskit.Set[string]) bool {
	target := sharedmisc.UnwrapExpression(callee)
	if ast.IsPropertyAccessExpression(target) || ast.IsElementAccessExpression(target) {
		member, found := coresyntaxast.StaticMemberName(target)
		return found && watchedMemberNames(member)
	}
	return ast.IsIdentifier(target) && boundNames().Has(target.Text())
}

func messageFor(binding *model.ModuleBinding) string {
	module := binding.Module
	exported := *binding.Exported
	var promiseForm string
	if promiseModule, found := promiseModuleFor[module]; found {
		promiseForm = "Import `" + exported + "` from `" + promiseModule + "` and `await` it"
	} else {
		promiseForm = "Wrap it once with `util.promisify(" + module + "." + exported + ")` and `await` the result"
	}
	return "`" + module + "." + exported + "()` is called with a callback, the older Node.js style. " + promiseForm +
		" inside try/catch, so its errors follow the same path as the rest of the async code instead of a separate `err` argument."
}

func isFunctionLiteral(node *ast.Node) bool {
	value := sharedmisc.UnwrapExpression(node)
	return value != nil && (ast.IsArrowFunction(value) || ast.IsFunctionExpression(value))
}

func isPromiseExecutor(node *ast.Node) bool {
	parent := tsx.Parent(node)
	return ast.IsNewExpression(parent) && ast.IsIdentifier(parent.Expression()) && parent.Expression().Text() == "Promise"
}

func callsWithFirstArgument(node *ast.Node, callees *jskit.Set[string], firstArgument string) bool {
	if ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && callees.Has(node.Expression().Text()) {
		first := firstArgumentAt(tsx.Arguments(node), 0)
		if first != nil && ast.IsIdentifier(first) && first.Text() == firstArgument {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
		return callsWithFirstArgument(child, callees, firstArgument)
	})
}

// A direct adapter already gives callers a promise for modules without a native promise API.
// Only recognize an error-first branch and settlement through the executor's own parameters.
func isNodePromiseAdapter(callback, executor *ast.Node, typeChecker *checker.Checker) bool {
	if !coresyntaxast.IsUnshadowedGlobal(tsx.Parent(executor).Expression(), "Promise", typeChecker) ||
		!ast.IsBlock(callback.Body()) || !ast.IsBlock(executor.Body()) {
		return false
	}
	// Registering several callbacks or scheduling one in a loop is not a one-call adapter.
	for _, statement := range tsx.Statements(executor.Body()) {
		if !ast.IsVariableStatement(statement) && statement != tsx.Parent(tsx.Parent(callback)) {
			return false
		}
	}
	parameters := tsx.Parameters(executor)
	if len(parameters) != 2 {
		return false
	}
	statements := tsx.Statements(callback.Body())
	if len(statements) == 0 || len(statements) > 2 || !ast.IsIfStatement(statements[0]) {
		return false
	}
	guard := statements[0].AsIfStatement()
	errorName := tsx.Parameters(callback)[0].Name()
	if !ast.IsIdentifier(guard.Expression) || guard.Expression.Text() != errorName.Text() {
		return false
	}

	failure := adapterStatement(guard.ThenStatement)
	success := guard.ElseStatement
	if len(statements) == 2 {
		if success != nil || failure == nil || !ast.IsReturnStatement(failure) {
			return false
		}
		success = statements[1]
	}
	return callsExecutorParameter(failure, parameters[1], errorName, typeChecker) &&
		callsExecutorParameter(adapterStatement(success), parameters[0], nil, typeChecker)
}

func adapterStatement(statement *ast.Node) *ast.Node {
	if statement != nil && ast.IsBlock(statement) {
		statements := tsx.Statements(statement)
		if len(statements) != 1 {
			return nil
		}
		return statements[0]
	}
	return statement
}

func callsExecutorParameter(statement, parameter, errorName *ast.Node, typeChecker *checker.Checker) bool {
	if statement == nil || (!ast.IsExpressionStatement(statement) && !ast.IsReturnStatement(statement)) {
		return false
	}
	call := statement.Expression()
	if call == nil || !ast.IsCallExpression(call) || !ast.IsIdentifier(call.Expression()) {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(call.Expression())
	if symbol == nil || symbol != typeChecker.GetSymbolAtLocation(parameter.Name()) {
		return false
	}
	arguments := tsx.Arguments(call)
	return errorName == nil || (len(arguments) == 1 && ast.IsIdentifier(arguments[0]) &&
		typeChecker.GetSymbolAtLocation(arguments[0]) == typeChecker.GetSymbolAtLocation(errorName))
}

// addBindingNames adds every name a declaration name or destructuring pattern binds.
func addBindingNames(names *jskit.Set[string], pattern *ast.Node) {
	for _, binding := range architecture.BindingNames(pattern) {
		names.Add(binding.Text())
	}
}

// The parameters of a function and the variables its body declares at the top, such as
// `const callback = typeof options === 'function' ? options : maybeCallback`.
func outerNames(outer *ast.Node) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	for _, parameter := range tsx.Parameters(outer) {
		addBindingNames(names, parameter.Name())
	}
	body := outer.Body()
	if body != nil && ast.IsBlock(body) {
		for _, statement := range tsx.Statements(body) {
			if !ast.IsVariableStatement(statement) {
				continue
			}
			for _, declaration := range statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes {
				addBindingNames(names, declaration.Name())
			}
		}
	}
	return names
}

// `function lookup(host, options, callback) { dns.lookup(host, options, (err, address) => callback(err, address)); }`
// implements a callback API itself, such as an http agent's `lookup` hook, so the inner call cannot just be awaited.
func forwardsErrorToOuterCallback(callback *ast.Node, module string, typeChecker *checker.Checker) bool {
	literal := sharedmisc.UnwrapExpression(callback)
	if literal == nil || (!ast.IsArrowFunction(literal) && !ast.IsFunctionExpression(literal)) {
		return false
	}
	parameters := tsx.Parameters(literal)
	if len(parameters) == 0 {
		return false
	}
	errorName := parameters[0].Name()
	outer := tsx.FindAncestor(tsx.Parent(literal), ast.IsFunctionLike)
	if errorName == nil || !ast.IsIdentifier(errorName) || outer == nil {
		return false
	}
	if isPromiseExecutor(outer) {
		return promiseModuleFor[module] == "" && isNodePromiseAdapter(literal, outer, typeChecker)
	}
	return callsWithFirstArgument(literal.Body(), outerNames(outer), errorName.Text())
}

// Only a call whose result is discarded, so nothing depends on what the callback form returns.
func isCallbackCandidate(node *ast.Node) bool {
	if !ast.IsCallExpression(node) || !ast.IsExpressionStatement(tsx.Parent(node)) {
		return false
	}
	arguments := tsx.Arguments(node)
	return len(arguments) >= 2 && isFunctionLiteral(arguments[len(arguments)-1])
}

func hasWatchedModuleLiteral(text string) bool {
	return (strings.Contains(text, "fs") || strings.Contains(text, "dns") ||
		strings.Contains(text, "crypto") || strings.Contains(text, "zlib")) && watchedModuleLiteral.Test(text)
}

// checkNodeCallbackApis takes isolatedChecker for the type checker of the original program: it is called at most once,
// on the first candidate, so the checker is built lazily. A nil isolatedChecker, or one that returns nil, skips the
// rule: ImportedMember needs a checker.
func checkNodeCallbackApis(isolatedChecker func() *checker.Checker, sourceFile *ast.SourceFile, file string) []*rule.Finding {
	if !hasWatchedModuleLiteral(sourceFile.Text()) {
		return []*rule.Finding{}
	}
	findings := []*rule.Finding{}
	var typeChecker *checker.Checker
	checkerResolved := false
	var boundNames *jskit.Set[string]
	watchedNames := func() *jskit.Set[string] {
		if boundNames == nil {
			boundNames = watchedBindingNames(sourceFile)
		}
		return boundNames
	}
	maintanalysis.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) {
		if !isCallbackCandidate(node) || !mayNameWatchedApi(node.Expression(), watchedNames) {
			return
		}
		if !checkerResolved {
			checkerResolved = true
			if isolatedChecker != nil {
				typeChecker = isolatedChecker()
			}
		}
		if typeChecker == nil {
			return
		}
		binding := coresyntaxast.ImportedMember(node.Expression(), typeChecker)
		if binding == nil || binding.Exported == nil || *binding.Exported == "" || !callbackMembers[binding.Module][*binding.Exported] {
			return
		}
		arguments := tsx.Arguments(node)
		if forwardsErrorToOuterCallback(arguments[len(arguments)-1], binding.Module, typeChecker) {
			return
		}
		line, character := tsx.ECMALineAndCharacter(sourceFile, tsx.Start(sourceFile, node))
		findings = append(findings, rule.NewFinding(file, line+1, character+1, "node-callback-api", messageFor(binding)))
	})
	return findings
}
