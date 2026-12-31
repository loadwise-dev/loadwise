// path-traversal: a file-system path built from request data.
package injectionrequestforgery

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestforgerycollection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/taintpath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const pathTraversalRuleId = "path-traversal"

func pathTraversalMessage(label string) string {
	return "This file path includes `" + label + "`. Check that its resolved location stays inside the intended directory, or validate the entire filename against the application's allowed format before opening it."
}

const uploadNameReason = "The path uses an uploaded file name; multer (busboy) strips directories from it, so confirm the upload parser does."

var uploadNameLabel = jsre.MustCompile(`\.(?:originalname|originalFilename)\b`, "")

// Project helpers that check a path, or pin an id so that no separator remains.
var validatedKinds = []string{"path", "id"}
var fsModules = stringSet([]string{"fs", "fs/promises", "fs-extra", "graceful-fs"})

// fs functions whose first argument is a path; Sync and Promise forms share the name without the
// suffix.
var onePathFunctions = stringSet([]string{
	"access",
	"appendFile",
	"chmod",
	"chown",
	"createReadStream",
	"createWriteStream",
	"emptyDir",
	"ensureDir",
	"ensureFile",
	"lstat",
	"mkdir",
	"mkdirp",
	"mkdirs",
	"open",
	"opendir",
	"outputFile",
	"outputJson",
	"readFile",
	"readJson",
	"readdir",
	"readlink",
	"realpath",
	"remove",
	"rm",
	"rmdir",
	"stat",
	"truncate",
	"unlink",
	"utimes",
	"writeFile",
	"writeJson",
})

// fs functions that take a source and a destination path.
var twoPathFunctions = stringSet([]string{"copy", "copyFile", "cp", "link", "move", "rename", "symlink"})
var allPathFunctions = stringSet(sortedKeys(onePathFunctions), sortedKeys(twoPathFunctions))

// baseName is `name?.endsWith('Sync') ? name.slice(0, -4) : name` for a defined name.
func baseName(name string) string {
	if strings.HasSuffix(name, "Sync") {
		return name[:len(name)-4]
	}
	return name
}

func optionsObject(argument *ast.Node, context *model.SecurityRuleContext) *ast.Node {
	current := sharedmisc.UnwrapExpression(argument)
	for depth := 0; depth < 4 && ast.IsIdentifier(current); depth++ {
		initializer := sharedmisc.ConstInitializer(current, context.Checker)
		if initializer == nil {
			return nil
		}
		current = initializer
	}
	if ast.IsObjectLiteralExpression(current) {
		return current
	}
	return nil
}

func allStaticPathSources(nodes []*ast.Node, context *model.SecurityRuleContext, depth int) bool {
	for _, node := range nodes {
		if !isStaticPathSource(node, context, depth) {
			return false
		}
	}
	return true
}

func isStaticPathSource(node *ast.Node, context *model.SecurityRuleContext, depth int) bool {
	if depth >= 4 {
		return false
	}
	value := sharedmisc.UnwrapExpression(node)
	if ast.IsStringLiteralLike(value) {
		return depth > 0 || len(jskit.Trim(value.Text())) > 0
	}
	if ast.IsTemplateExpression(value) {
		for _, span := range value.AsTemplateExpression().TemplateSpans.Nodes {
			if !isStaticPathSource(span.AsTemplateSpan().Expression, context, depth+1) {
				return false
			}
		}
		return true
	}
	if ast.IsIdentifier(value) {
		if value.Text() == "__dirname" || value.Text() == "__filename" {
			return true
		}
		initializer := sharedmisc.ConstInitializer(value, context.Checker)
		return initializer != nil && isStaticPathSource(initializer, context, depth+1)
	}
	if ast.IsPropertyAccessExpression(value) &&
		value.Name().Text() == "dirname" &&
		ast.IsMetaProperty(sharedmisc.UnwrapExpression(value.Expression())) {
		return true
	}
	if ast.IsCallExpression(value) {
		callee := sharedmisc.UnwrapExpression(value.Expression())
		if ast.IsPropertyAccessExpression(callee) &&
			ast.IsIdentifier(callee.Expression()) &&
			callee.Expression().Text() == "process" &&
			callee.Name().Text() == "cwd" &&
			len(tsx.Arguments(value)) == 0 {
			return true
		}
		library := context.LibraryCall(value)
		isResolve := (library != nil && library.Method != nil && *library.Method == "resolve") || libraryExported(library) == "resolve"
		isJoin := (library != nil && library.Method != nil && *library.Method == "join") || libraryExported(library) == "join"
		// `path.resolve()` and `path.join()` with no arguments are the working directory, like `process.cwd()`.
		if libraryModule(library) == "path" && (isJoin || isResolve) {
			return allStaticPathSources(tsx.Arguments(value), context, depth+1)
		}
	}
	return false
}

// rootEvaluation is `{ confined, rootValue? }`.
type rootEvaluation struct {
	confined  bool
	rootValue *ast.Node
}

func responseRootEvaluation(call *ast.Node, context *model.SecurityRuleContext) rootEvaluation {
	var rootValue *ast.Node
	arguments := tsx.Arguments(call)
	if len(arguments) > 1 {
		for _, argument := range arguments[1:] {
			options := optionsObject(argument, context)
			if options == nil {
				continue
			}
			// property is nil for both undefined and 'unknown'.
			property, _ := coresyntaxast.EffectiveProperty(options, "root", &coresyntaxast.EffectivePropertyOptions{GuardSpreadGetters: true}, 0)
			if property == nil {
				return rootEvaluation{confined: false}
			}
			var value *ast.Node
			if ast.IsPropertyAssignment(property) {
				value = property.Initializer()
			} else if ast.IsShorthandPropertyAssignment(property) {
				value = property.Name()
			}
			if value == nil {
				return rootEvaluation{confined: false}
			}
			rootValue = value
		}
	}
	if rootValue == nil {
		return rootEvaluation{confined: false}
	}
	unwrapped := sharedmisc.UnwrapExpression(rootValue)
	resolved := unwrapped
	if ast.IsIdentifier(unwrapped) {
		if initializer := sharedmisc.ConstInitializer(unwrapped, context.Checker); initializer != nil {
			resolved = initializer
		}
	}
	if coresyntaxast.StaticNullish(resolved, context.Checker) {
		return rootEvaluation{confined: false}
	}
	if context.Taint.Trace(rootValue, model.SinkKindPath, nil) != nil {
		return rootEvaluation{confined: false, rootValue: rootValue}
	}
	if isStaticPathSource(rootValue, context, 0) {
		return rootEvaluation{confined: true}
	}
	return rootEvaluation{confined: false, rootValue: rootValue}
}

// argumentsPrefix is `call.arguments.slice(0, count)`.
func argumentsPrefix(call *ast.Node, count int) []*ast.Node {
	arguments := tsx.Arguments(call)
	if len(arguments) < count {
		count = len(arguments)
	}
	return append([]*ast.Node{}, arguments[:count]...)
}

// The path arguments of an fs call, or of `res.sendFile` / `res.download` / `res.render` without a
// trusted static `root` option.
func pathArguments(call *ast.Node, context *model.SecurityRuleContext) []*ast.Node {
	if len(tsx.Arguments(call)) == 0 {
		return []*ast.Node{}
	}
	callee := strip(call.Expression())
	if ast.IsPropertyAccessExpression(callee) && secmisc.IsResponseReceiver(callee.Expression()) {
		method := callee.Name().Text()
		if method == "render" {
			return argumentsPrefix(call, 1)
		}
		if method != "sendFile" && method != "download" {
			return []*ast.Node{}
		}
		// `send` rejects `..` above `root`, so a trusted static root option makes the name safe.
		root := responseRootEvaluation(call, context)
		if root.confined {
			return []*ast.Node{}
		}
		if root.rootValue != nil {
			return []*ast.Node{astkit.RawArgument(call, 0), root.rootValue}
		}
		return argumentsPrefix(call, 1)
	}
	if ast.IsPropertyAccessExpression(callee) {
		if !allPathFunctions[baseName(callee.Name().Text())] {
			return []*ast.Node{}
		}
	}
	library := context.LibraryCall(call)
	if library == nil || library.Module == nil || !fsModules[*library.Module] {
		return []*ast.Node{}
	}
	var name string
	if library.Method != nil {
		name = baseName(*library.Method)
	} else if library.Exported != nil {
		name = baseName(*library.Exported)
	} else {
		return []*ast.Node{}
	}
	if onePathFunctions[name] {
		return argumentsPrefix(call, 1)
	}
	if twoPathFunctions[name] {
		return argumentsPrefix(call, 2)
	}
	return []*ast.Node{}
}

// A local const copy holds the same path string as its source. The containment matcher still
// proves that the source came from resolve/join and that its directory guard dominates the sink.
func localPathCopySource(argument *ast.Node, sink *ast.Node, typeChecker *checker.Checker) *ast.Node {
	target := strip(argument)
	if !ast.IsIdentifier(target) {
		return argument
	}
	binding := typeChecker.GetSymbolAtLocation(target)
	if binding == nil || binding.ValueDeclaration == nil {
		return argument
	}
	declaration := binding.ValueDeclaration
	if !ast.IsVariableDeclaration(declaration) ||
		!coresyntaxast.HasBitFlag(declaration.Parent.Flags, ast.NodeFlagsConst) ||
		declaration.End() > target.Pos() {
		return argument
	}
	source := strip(declaration.Initializer())
	if source == nil || !ast.IsIdentifier(source) {
		return argument
	}
	sourceBinding := typeChecker.GetSymbolAtLocation(source)
	if sourceBinding == nil || sourceBinding.ValueDeclaration == nil {
		return argument
	}
	sourceDeclaration := sourceBinding.ValueDeclaration
	owner := tsx.FindAncestor(sink, ast.IsFunctionLike)
	if sourceDeclaration.End() > source.Pos() ||
		owner == nil ||
		owner.Body() == nil ||
		tsx.FindAncestor(declaration, ast.IsFunctionLike) != owner ||
		tsx.FindAncestor(sourceDeclaration, ast.IsFunctionLike) != owner ||
		taintpath.IsReassigned(owner.Body(), binding, typeChecker, false, nil) ||
		taintpath.IsReassigned(owner.Body(), sourceBinding, typeChecker, false, nil) {
		return argument
	}
	return source
}

// UncontainedPathTrace returns the trace of the first path argument of a file call that request data reaches with no
// containment check, or nil.
func UncontainedPathTrace(call *ast.Node, context *model.SecurityRuleContext) *model.Trace {
	for _, argument := range pathArguments(call, context) {
		trace := context.Taint.Trace(argument, model.SinkKindPath, nil)
		if trace == nil {
			continue
		}
		containmentTarget := localPathCopySource(argument, call, context.Checker)
		if queryloopsguard.IsContainedPath(call, containmentTarget, context) ||
			requestforgerycollection.IsContainedByHelper(call, argument, context) ||
			requestforgerycollection.IsRelativelyContained(call, containmentTarget, context) ||
			requestforgerycollection.IsJoinedWithoutParentSegments(call, argument, context) ||
			requestforgerycollection.IsCanonicallyContained(call, context) ||
			queryloopsguard.IsProjectValidated(call, argument, validatedKinds, context) {
			continue
		}
		return trace
	}
	return nil
}

// CheckFilePath is the `path-traversal` check over a file call.
func CheckFilePath(call *ast.Node, context *model.SecurityRuleContext) {
	trace := UncontainedPathTrace(call, context)
	if trace == nil {
		return
	}
	runtime := sharedmisc.ClassifyExecutionContextOf(context.Context, context.File, nil).Runtime
	paths := pathArguments(call, context)
	reason := ""
	if runtime == sharedmisc.RuntimeCLITooling {
		reason = "Runs in CLI or developer tooling rather than a server request path."
	}
	if reason == "" {
		reason, _ = secmisc.HopReason(*trace)
	}
	if reason == "" && len(paths) == 1 {
		reason = requestforgerycollection.CheckedHelperReason(call, paths[0], context)
	}
	if reason == "" && len(paths) == 1 && requestforgerycollection.IsCollectionGated(call, paths[0], context) {
		reason = requestforgerycollection.CollectionGateReason
	}
	if reason == "" && len(paths) == 1 && requestforgerycollection.IsMembershipGated(call, paths[0], context) {
		reason = requestforgerycollection.MembershipGateReason
	}
	if reason == "" && len(paths) == 1 {
		reason = requestforgerycollection.DirectoryListingReason(call, paths[0], trace, context)
	}
	if reason == "" && uploadNameLabel.Test(trace.Label) {
		reason = uploadNameReason
	}
	context.Report(call, pathTraversalRuleId, pathTraversalMessage(trace.Label), reason, rule.NewObject().Set("taint", trace))
}
