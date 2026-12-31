package requestnode2

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/requestnode"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/jsnum"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var bcryptjsPackagePath = jsre.MustCompile(`[\\/]node_modules[\\/](?:@types[\\/])?bcryptjs[\\/]`, "")
var bcryptjsPrograms = rule.NewKey[bool](unitID + ".bcryptjsPrograms")

// A program without bcryptjs declarations can skip the per-call signature request.
func includesBcryptjs(program *rule.Program) bool {
	return bcryptjsPrograms.InProgram(program, func() bool {
		for _, source := range program.TS.GetSourceFiles() {
			if bcryptjsPackagePath.Test(source.FileName()) {
				return true
			}
		}
		return false
	})
}

func calledName(callee *ast.Node) *ast.Node {
	if ast.IsPropertyAccessExpression(callee) {
		return callee.Name()
	}
	if ast.IsIdentifier(callee) {
		return callee
	}
	return nil
}

// Use the exported name so import { hash as bcryptHash } still counts as hash.
func exportedName(call *ast.Node, typeChecker *checker.Checker) string {
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil {
		return ""
	}
	declaration := signature.Declaration()
	if declaration != nil && ast.IsFunctionLike(declaration) {
		if name := declaration.Name(); name != nil && ast.IsIdentifier(name) {
			return name.Text()
		}
	}
	return ""
}

func isBcryptjsCall(call *ast.Node, typeChecker *checker.Checker) bool {
	name := exportedName(call, typeChecker)
	if name != "hash" && name != "compare" {
		return false
	}
	signature := typeChecker.GetResolvedSignature(call)
	if signature == nil || signature.Declaration() == nil {
		return false
	}
	filename := system.NormalizeSlashes(ast.GetSourceFileOfNode(signature.Declaration()).FileName())
	const directory = "/node_modules/"
	start := strings.LastIndex(filename, directory)
	if start < 0 {
		return false
	}
	modulePath := filename[start+len(directory):]
	return strings.HasPrefix(modulePath, "bcryptjs/") || strings.HasPrefix(modulePath, "@types/bcryptjs/")
}

// The numeric cost when the rounds argument is a literal or a const the checker can resolve.
func costOf(call *ast.Node, typeChecker *checker.Checker) (float64, bool) {
	arguments := tsx.Arguments(call)
	if len(arguments) < 2 {
		return 0, false
	}
	typ := typeChecker.GetTypeAtLocation(tsx.Unreparse(arguments[1]))
	if !typ.IsNumberLiteral() {
		return 0, false
	}
	value, ok := typ.AsLiteralType().Value().(jsnum.Number)
	return float64(value), ok
}

func forEachBcryptjsCall(sourceFile *ast.SourceFile, typeChecker *checker.Checker, visitCall func(*ast.Node) bool) {
	stopped := false
	var visit func(*ast.Node)
	visit = func(node *ast.Node) {
		if stopped {
			return
		}
		if ast.IsCallExpression(node) && isBcryptjsCall(node, typeChecker) && visitCall(node) {
			stopped = true
			return
		}
		tsx.ForEachChild(node, visit)
	}
	visit(sourceFile.AsNode())
}

type bcryptjsSummary struct {
	first     *ast.Node
	cost      float64
	knownCost bool
}

var bcryptjsByFile = rule.NewKey[bcryptjsSummary](unitID + ".bcryptjsByFile")

func summarizeBcryptjs(context *rule.Context) bcryptjsSummary {
	return bcryptjsByFile.InFile(context, func() bcryptjsSummary {
		var summary bcryptjsSummary
		forEachBcryptjsCall(context.File, context.Checker, func(call *ast.Node) bool {
			if summary.first == nil {
				summary.first = call
			}
			// A separate genSalt call need not supply the salt used by this hash.
			if exportedName(call, context.Checker) == "hash" {
				summary.cost, summary.knownCost = costOf(call, context.Checker)
			}
			return summary.knownCost
		})
		return summary
	})
}

func Check(node *ast.Node, context *rule.Context) {
	if !includesBcryptjs(context.Program) {
		return
	}
	sourceFile := ast.GetSourceFileOfNode(node)
	if sharedmisc.TestPathKindInProjectOf(context, sourceFile.FileName(), func(file string) string {
		return requestnode.TestRelativePath(context.FS(), file)
	}) != sharedmisc.TestPathNone {
		return
	}
	if !isBcryptjsCall(node, context.Checker) {
		return
	}
	summary := summarizeBcryptjs(context)
	if summary.first != node {
		return
	}
	name := calledName(ast.SkipOuterExpressions(tsx.Unreparse(node.Expression()), ast.OEKAll))
	if name == nil {
		return
	}
	costText := "a typical cost of 10-12"
	if summary.knownCost {
		costText = "cost " + jskit.NumberToString(summary.cost)
	}
	context.Report(name, "password-hash-pure-js",
		"`bcryptjs` is pure JavaScript, so every hash or compare at "+costText+" burns roughly 50-400 ms of main-thread CPU (the async variant only yields between chunks), stalling every other request in the process. Use native `bcrypt`, `@node-rs/bcrypt` or `argon2`, which hash on the libuv threadpool. Reported once per file. Caveat: the native packages need a build or prebuilt binary at install time, and hashes stay compatible with bcryptjs.", "", nil)
}
