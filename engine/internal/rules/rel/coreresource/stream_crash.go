package coreresource

import (
	"encoding/json"
	"path"
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	ruleproof "github.com/loadwise-dev/loadwise/engine/internal/shared/evidence"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestsources"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// endsServerWhenItFails recognises the streams whose everyday failures (a missing file, a full disk, a dropped
// connection) arrive as an `error` event that ends the process when nobody listens. Node drops such an event of an
// incoming message, which is what an HTTP client hands out, and axios adds a listener of its own to a response stream.
func endsServerWhenItFails(stream *ast.Node, context *rule.Context) bool {
	opens := func(value *ast.Node) bool { return opensFailingStream(value, context) }
	if !ast.IsIdentifier(stream) {
		return opens(stream)
	}
	return anyHeldValue(stream, context, opens) &&
		hasOnlyKnownUses(context.Checker.GetSymbolAtLocation(stream).ValueDeclaration, context)
}

func opensFailingStream(value *ast.Node, context *rule.Context) bool {
	if !ast.IsCallExpression(value) {
		return false
	}
	switch name, _ := coresyntaxast.CalleeName(value, nil); name {
	case "createReadStream", "createWriteStream", "fromWeb":
		return !callsProjectFunction(value, context)
	}
	return false
}

// callsProjectFunction reports a function of the project with one of these names, which may add the listener itself. An
// interface of the project counts as well: the class behind it is not visible at the call.
func callsProjectFunction(call *ast.Node, context *rule.Context) bool {
	signature := context.Checker.GetResolvedSignature(call)
	return signature != nil && signature.Declaration() != nil &&
		!ast.GetSourceFileOfNode(signature.Declaration()).IsDeclarationFile
}

// hasOnlyKnownUses reports that the code only pipes the stream, reads its members and listens to other events. A
// stream that is handed to other code, or that has another name, may get its error listener there.
func hasOnlyKnownUses(declaration *ast.Node, context *rule.Context) bool {
	return !slices.ContainsFunc(requestnode.BindingUses(declaration, context.Checker), func(use *ast.Node) bool {
		return !isKnownStreamUse(use)
	}) && !isShorthandValue(perfmisc.FunctionBody(declaration), declaration.Name().Text())
}

// keepsDestination reports that nothing else receives the destination, which `.pipe()` returns: the helper in
// `await written(request.pipe(file))` may listen for its errors.
func keepsDestination(pipe *ast.Node, context *rule.Context) bool {
	for result := pipe; ; {
		result = sharedmisc.OutermostExpression(result)
		parent := tsx.Parent(result)
		switch {
		case ast.IsExpressionStatement(parent), ast.IsArrowFunction(parent) && isPromiseExecutor(parent):
			return true
		case ast.IsVariableDeclaration(parent) && ast.IsIdentifier(parent.Name()):
			return hasOnlyKnownUses(parent, context)
		case (!ast.IsPropertyAccessExpression(parent) && !ast.IsElementAccessExpression(parent)) || !isKnownStreamUse(result):
			return false
		}
		// `.on("finish", done)` returns the destination once more.
		result = chainedMethodCall(result, errorListenerMethods)
		if result == nil {
			return true
		}
	}
}

// isShorthandValue finds `track({ stream })`, where the name resolves to the property instead of the variable.
func isShorthandValue(scope *ast.Node, name string) bool {
	return tsx.ForEachChildUntil(scope, func(node *ast.Node) bool {
		return ast.IsShorthandPropertyAssignment(node) && node.Name().Text() == name || isShorthandValue(node, name)
	})
}

func isKnownStreamUse(use *ast.Node) bool {
	value := sharedmisc.OutermostExpression(use)
	parent := tsx.Parent(value)
	switch parent.Kind {
	case ast.KindBinaryExpression:
		switch parent.AsBinaryExpression().OperatorToken.Kind {
		case ast.KindEqualsEqualsEqualsToken, ast.KindExclamationEqualsEqualsToken, ast.KindEqualsEqualsToken, ast.KindExclamationEqualsToken:
			return true
		case ast.KindEqualsToken:
			return tsx.Unreparse(parent.AsBinaryExpression().Left) == value
		}
	case ast.KindIfStatement, ast.KindPrefixUnaryExpression:
		return true
	case ast.KindCallExpression:
		return isMethodCall(parent, pipeMethod)
	case ast.KindPropertyAccessExpression, ast.KindElementAccessExpression:
		method, ok := coresyntaxast.StaticMemberName(parent)
		if !ok || tsx.Unreparse(parent.Expression()) != value {
			return false
		}
		if !errorListenerMethods[method] {
			return true
		}
		call := chainedMethodCall(value, errorListenerMethods)
		if call == nil {
			return false
		}
		arguments := tsx.Arguments(call)
		return len(arguments) > 0 && ast.IsStringLiteralLike(tsx.Unreparse(arguments[0])) && !isErrorListener(call)
	}
	return false
}

var commandLineUse = rule.NewKey[bool](unitID + ".commandLineUse")

func readsCommandLine(context *rule.Context) bool {
	if !strings.Contains(context.Text, "argv") && !strings.Contains(context.Text, "parseArgs") {
		return false
	}
	for _, node := range tsx.Preorder(context.File) {
		if ast.IsPropertyAccessExpression(node) && node.Name().Text() == "argv" {
			receiver := sharedmisc.UnwrapExpression(node.Expression())
			if coresyntaxast.IsUnshadowedGlobal(receiver, "process", context.Checker) {
				return true
			}
			if origin := importedReference(receiver, context.Checker); origin != nil && origin.moduleName == "process" {
				return true
			}
		}
		if ast.IsCallExpression(node) {
			if name, _ := coresyntaxast.CalleeName(node, nil); name == "parseArgs" {
				return true
			}
		}
	}
	return false
}

// A Vite or Storybook hook and a file that reads its command line serve a developer's own machine.
func isDevelopmentServer(node *ast.Node, context *rule.Context) bool {
	if strings.Contains(system.NormalizeSlashes(context.File.FileName()), "/.storybook/") ||
		commandLineUse.InFile(context, func() bool { return readsCommandLine(context) }) ||
		sharedmisc.ClassifyExecutionContextOf(context, context.File, context.Program.TS).Runtime == sharedmisc.RuntimeCLITooling {
		return true
	}
	return isInServerHook(node) || isUsedInServerHook(node, context)
}

func isInServerHook(node *ast.Node) bool {
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		if !ast.IsMethodDeclaration(ancestor) && !ast.IsPropertyAssignment(ancestor) || !ast.IsIdentifier(ancestor.Name()) {
			return false
		}
		name := ancestor.Name().Text()
		return name == "configureServer" || name == "configurePreviewServer"
	}) != nil
}

// isUsedInServerHook: `const serve = (request, response) => {...}` of the file, which the hook hands to the server.
func isUsedInServerHook(node *ast.Node, context *rule.Context) bool {
	if !strings.Contains(context.Text, "configureServer") && !strings.Contains(context.Text, "configurePreviewServer") {
		return false
	}
	return tsx.FindAncestor(node, func(ancestor *ast.Node) bool {
		return (ast.IsFunctionDeclaration(ancestor) || ast.IsVariableDeclaration(ancestor)) && ancestor.Name() != nil &&
			slices.ContainsFunc(requestnode.BindingUses(ancestor, context.Checker), isInServerHook)
	}) != nil
}

func serverCrashReason(pipe, destination *ast.Node, unheard []*ast.Node, context *rule.Context) string {
	if requestsources.EnclosingRequestHandler(pipe) == nil {
		return ""
	}
	// Preserve the file or network proof before tracing a cursor factory.
	reason := ""
	if slices.ContainsFunc(unheard, func(stream *ast.Node) bool {
		return endsServerWhenItFails(stream, context) && (stream != destination || keepsDestination(pipe, context))
	}) {
		reason = ruleproof.ServerCrash
	} else if slices.ContainsFunc(unheard, func(stream *ast.Node) bool {
		return stream != destination && returnsCursorStream(stream, context)
	}) {
		reason = ruleproof.CursorStreamCrash
	}
	if reason != "" && isDevelopmentServer(pipe, context) {
		return ""
	}
	return reason
}

var unreferencedExportCache = rule.NewKey[map[string]string](unitID + ".unreferencedExport")

const unreferencedExportMessage = "This pipe runs only inside an exported function that is never imported or called in this project."

func unreferencedExportReason(node *ast.Node, context *rule.Context) string {
	if context.Program == nil || context.Program.TS == nil || context.File == nil {
		return ""
	}
	name, decl := enclosingTopLevelExport(node)
	if name == "" || decl == nil {
		return ""
	}
	cache := unreferencedExportCache.InProgram(context.Program, func() map[string]string {
		return map[string]string{}
	})
	key := context.File.FileName() + "\x00" + name
	if cached, ok := cache[key]; ok {
		return cached
	}
	reason := ""
	if isAppPackage(context) && !exportIsReferenced(context, name, decl) {
		reason = unreferencedExportMessage
	}
	cache[key] = reason
	return reason
}

func enclosingTopLevelExport(node *ast.Node) (string, *ast.Node) {
	var top *ast.Node
	for current := node; current != nil; current = tsx.Parent(current) {
		if ast.IsSourceFile(tsx.Parent(current)) {
			top = current
			break
		}
	}
	if top == nil {
		return "", nil
	}
	if ast.IsFunctionDeclaration(top) && isExported(top) && top.Name() != nil && ast.IsIdentifier(top.Name()) {
		return top.Name().Text(), top.Name()
	}
	if ast.IsVariableStatement(top) && tsx.HasModifier(top, ast.KindExportKeyword) {
		decls := top.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes
		if len(decls) == 1 && ast.IsIdentifier(decls[0].Name()) {
			init := decls[0].Initializer()
			if init != nil && (ast.IsArrowFunction(init) || ast.IsFunctionExpression(init)) {
				return decls[0].Name().Text(), decls[0].Name()
			}
		}
	}
	return "", nil
}

func isAppPackage(context *rule.Context) bool {
	dir := tspath.GetDirectoryPath(system.NormalizeSlashes(context.File.FileName()))
	for {
		pkgPath := tspath.CombinePaths(dir, "package.json")
		if text, ok := context.FS().ReadFile(pkgPath); ok {
			var pkg struct {
				Main    string          `json:"main"`
				Module  string          `json:"module"`
				Types   string          `json:"types"`
				Typings string          `json:"typings"`
				Exports json.RawMessage `json:"exports"`
				Bin     json.RawMessage `json:"bin"`
			}
			if json.Unmarshal([]byte(text), &pkg) != nil {
				return false
			}
			return pkg.Main == "" && pkg.Module == "" && pkg.Types == "" && pkg.Typings == "" &&
				len(pkg.Exports) == 0 && len(pkg.Bin) == 0
		}
		parent := tspath.GetDirectoryPath(dir)
		if parent == dir || parent == "" {
			return false
		}
		dir = parent
	}
}

func exportIsReferenced(context *rule.Context, name string, decl *ast.Node) bool {
	// Reject any reference to the exported name in its own file outside the declaration itself.
	if hasOtherIdentifier(context.File.AsNode(), name, decl) {
		return true
	}
	stem := fileStem(context.File.FileName())
	// Index modules can be imported via their parent directory without naming "index".
	if stem == "" || stem == "index" {
		return true
	}
	currentPath := system.NormalizeSlashes(context.File.FileName())
	otherFiles := 0
	for _, sourceFile := range context.Program.TS.SourceFiles() {
		if sourceFile.IsDeclarationFile || system.NormalizeSlashes(sourceFile.FileName()) == currentPath {
			continue
		}
		otherFiles++
		text := sourceFile.Text()
		if strings.Contains(text, name) {
			return true
		}
		if importsModuleBroadly(sourceFile, stem) {
			return true
		}
	}
	// A single-file program (such as isolated file analysis) cannot prove an export is unused across a project.
	return otherFiles == 0
}

func hasOtherIdentifier(root *ast.Node, name string, decl *ast.Node) bool {
	found := false
	perfmisc.ForEachInScope(root, func(node *ast.Node) {
		if found || node == decl || !ast.IsIdentifier(node) || node.Text() != name {
			return
		}
		found = true
	})
	return found
}

func fileStem(fileName string) string {
	base := path.Base(system.NormalizeSlashes(fileName))
	if dot := strings.LastIndex(base, "."); dot > 0 {
		return base[:dot]
	}
	return base
}

func importsModuleBroadly(sourceFile *ast.SourceFile, stem string) bool {
	text := sourceFile.Text()
	if strings.Contains(text, stem) {
		for _, stmt := range tsx.Statements(sourceFile.AsNode()) {
			if statementImportsBroadly(stmt, stem) {
				return true
			}
		}
	}
	// Dynamic import() or require() can load the module or iterate its exports without naming them.
	if !strings.Contains(text, "import(") && !strings.Contains(text, "import (") && !strings.Contains(text, "require(") {
		return false
	}
	return callsDynamicLoader(sourceFile.AsNode(), stem)
}

func statementImportsBroadly(stmt *ast.Node, stem string) bool {
	if !ast.IsImportDeclaration(stmt) && !ast.IsExportDeclaration(stmt) {
		return false
	}
	spec := stmt.ModuleSpecifier()
	if spec == nil || !ast.IsStringLiteralLike(spec) || !strings.Contains(spec.Text(), stem) {
		return false
	}
	if ast.IsExportDeclaration(stmt) {
		return stmt.AsExportDeclaration().ExportClause == nil
	}
	if !ast.IsImportDeclaration(stmt) {
		return false
	}
	clause := stmt.AsImportDeclaration().ImportClause
	if clause == nil {
		return true
	}
	bindings := clause.AsImportClause().NamedBindings
	return bindings != nil && ast.IsNamespaceImport(bindings)
}

func callsDynamicLoader(root *ast.Node, stem string) bool {
	found := false
	perfmisc.ForEachInScope(root, func(node *ast.Node) {
		if found || !ast.IsCallExpression(node) {
			return
		}
		callee := node.Expression()
		isDynamic := callee.Kind == ast.KindImportKeyword || (ast.IsIdentifier(callee) && callee.Text() == "require")
		if !isDynamic {
			return
		}
		args := node.Arguments()
		if len(args) == 0 || !ast.IsStringLiteralLike(args[0]) {
			found = true
			return
		}
		if strings.Contains(args[0].Text(), stem) {
			found = true
		}
	})
	return found
}
