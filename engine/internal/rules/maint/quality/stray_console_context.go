package quality

import (
	"slices"
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Files and calls where printing is the point, recognised by what the file is and who runs it, not by its message.
const (
	nonProductionNameReason = "The path names a mock, stub, end-to-end, smoke, demo, sample, fixture or code generation program, where console output is expected."
	toolScriptReason        = "Only a build, generate or test script of this package runs this file, so printing reports progress to whoever runs it."
	listenBannerReason      = "This message is printed once, when the server starts listening."
)

// A marker counts when it ends a name (`billing-e2e`) or is followed by a word that keeps its
// meaning, so `mock-interview`, `e2e-encryption` and `smoke-detector` stay production code.
var (
	mockFollowers  = jskit.NewSet("server", "servers", "api", "apis", "service", "services", "backend", "app", "data", "test", "tests", "helpers")
	testFollowers  = jskit.NewSet("test", "tests", "testing", "server", "helpers", "helper", "utils", "setup")
	demoFollowers  = jskit.NewSet("app", "apps", "server", "project", "projects")
	nameMarkers    = map[string]*jskit.Set[string]{"mock": mockFollowers, "mocks": mockFollowers, "stub": mockFollowers, "stubs": mockFollowers, "e2e": testFollowers, "smoke": testFollowers, "codegen": testFollowers, "demo": demoFollowers, "demos": demoFollowers, "sample": demoFollowers, "samples": demoFollowers, "fixture": testFollowers, "fixtures": testFollowers, "harness": testFollowers}
	showcaseMarker = jskit.NewSet("demo", "demos", "sample", "samples")
	// Inside a source tree `demo` and `samples` can be a product feature or a laboratory's records.
	sourceTreeFolders = jskit.NewSet("src", "app", "lib", "server", "modules", "services", "routes", "api", "features")
	buildFolders      = jskit.NewSet("buildsrc", "build-tools", "build-scripts", "build-utils", "codegen", "testdata", "test-data")
	// Inside a source tree these are screens or endpoints of the product.
	toolFolders = jskit.NewSet("devtools", "dev-tools")

	toolScriptWords   = jskit.NewSet("generate", "gen", "codegen", "build", "prebuild", "postbuild", "pack", "prepack", "package", "seed", "mock", "stub", "stubs", "test", "e2e", "smoke", "lint", "check", "typecheck", "contract", "contracts", "schema", "docs", "release", "prepare", "preinstall", "postinstall", "copy", "backup", "clean", "setup")
	anywhereToolWords = jskit.NewSet("mock", "stub", "stubs", "e2e", "smoke", "test")
	scriptRunners     = jskit.NewSet("node", "tsx", "ts-node", "vite-node", "babel-node", "bun", "zx")
	runnerWords       = jskit.NewSet("watch", "run")
	runnerValueFlags  = jskit.NewSet("-r", "--require", "--import", "--loader", "--experimental-loader", "--env-file", "--conditions")
)

// nameWords splits `xtream-mock-server` or `mockServer` into lower-case words; digits stay with their letters.
func nameWords(name string) []string {
	words := []string{}
	start := 0
	previous := rune(0)
	for index, character := range name {
		isSeparator := character == '-' || character == '_' || character == '.'
		if isSeparator || (unicode.IsUpper(character) && (unicode.IsLower(previous) || unicode.IsDigit(previous))) {
			if index > start {
				words = append(words, strings.ToLower(name[start:index]))
			}
			start = index
			if isSeparator {
				start = index + 1
			}
		}
		previous = character
	}
	if start < len(name) {
		words = append(words, strings.ToLower(name[start:]))
	}
	return words
}

func hasNonProductionName(file string) bool {
	segments := strings.Split(file, "/")
	last := len(segments) - 1
	segments[last] = fileExtension.Replace(segments[last], func(*jsre.Match) string { return "" })
	inSourceTree := false
	for position, segment := range segments {
		if folder := strings.ToLower(segment); buildFolders.Has(folder) || !inSourceTree && toolFolders.Has(folder) {
			return true
		}
		words := nameWords(segment)
		for index, marker := range words {
			followers, isMarker := nameMarkers[marker]
			if !isMarker || (inSourceTree && showcaseMarker.Has(marker)) {
				continue
			}
			if index == len(words)-1 {
				return true
			}
			// An API tool can offer mock servers: src/mock-server/ is then a feature.
			isFeature := inSourceTree && position < last && followers == mockFollowers
			if followers.Has(words[index+1]) && !isFeature {
				return true
			}
		}
		inSourceTree = inSourceTree || sourceTreeFolders.Has(segment)
	}
	return false
}

func exportsSomething(sourceFile *ast.SourceFile) bool {
	return slices.ContainsFunc(tsx.Statements(sourceFile.AsNode()), func(statement *ast.Node) bool {
		return ast.IsExportDeclaration(statement) ||
			ast.IsExportAssignment(statement) ||
			tsx.HasModifier(statement, ast.KindExportKeyword)
	})
}

// runByToolScriptOnly is true for a program that the nearest package.json runs from build, generate or test scripts
// and from no other script, so it is never how the application itself is started.
func runByToolScriptOnly(fileSystem vfs.FS, sourceFile *ast.SourceFile) bool {
	if exportsSomething(sourceFile) || strings.Contains(sourceFile.Text(), "module.exports") {
		return false
	}
	fileName := system.NormalizeSlashes(sourceFile.FileName())
	return remembered(fileSystem, "tool-script", fileName, searchToolScripts)
}

func searchToolScripts(fileSystem vfs.FS, fileName string) bool {
	root, found := frontendlifecycle.NearestPackageRoot(fileSystem, tspath.GetDirectoryPath(fileName))
	if !found {
		return false
	}
	parsed, err := system.ParseJsonFileOrdered(fileSystem, tspath.CombinePaths(root, "package.json"))
	manifest, isObject := parsed.(*jskit.Map[string, any])
	if err != nil || !isObject {
		return false
	}
	section, _ := manifest.Get("scripts")
	scripts, isObject := section.(*jskit.Map[string, any])
	if !isObject {
		return false
	}
	runByTool := false
	for _, name := range scripts.Keys() {
		value, _ := scripts.Get(name)
		command, isText := value.(string)
		if !isText || !runsFile(command, root, fileName) {
			continue
		}
		if !isToolScript(name) {
			return false
		}
		runByTool = true
	}
	return runByTool
}

func isToolScript(name string) bool {
	words := strings.FieldsFunc(strings.ToLower(name), func(character rune) bool { return strings.ContainsRune(":-_.", character) })
	return len(words) > 0 && (toolScriptWords.Has(words[0]) || slices.ContainsFunc(words, anywhereToolWords.Has))
}

// runsFile is true when a JavaScript runner in the command executes the file; a bundler that only reads it does not.
func runsFile(command, root, fileName string) bool {
	for _, part := range strings.FieldsFunc(command, func(character rune) bool { return character == '&' || character == ';' || character == '|' }) {
		tokens := strings.Fields(part)
		for len(tokens) > 0 && (tokens[0] == "cross-env" || tokens[0] == "npx" || strings.Contains(tokens[0], "=")) {
			tokens = tokens[1:]
		}
		if len(tokens) == 0 || !scriptRunners.Has(tokens[0]) {
			continue
		}
		for index := 1; index < len(tokens); index++ {
			token := strings.Trim(tokens[index], `"'`)
			if runnerValueFlags.Has(token) {
				index++
				continue
			}
			if strings.HasPrefix(token, "-") || runnerWords.Has(token) {
				continue
			}
			if tspath.ResolvePath(root, token) == fileName {
				return true
			}
			break
		}
	}
	return false
}

// `server.listen(port, () => console.log(...))`, `serve(options, onReady)` and `server.on('listening', ...)` run once.
func isListenBanner(node *ast.Node) bool {
	handler := tsx.FindAncestor(node, ast.IsFunctionLike)
	if handler != nil && (loggerCandidateName(handler) == "onListen" || loggerCandidateName(tsx.Parent(handler)) == "onListen") {
		return true
	}
	if handler == nil || !ast.IsCallExpression(tsx.Parent(handler)) {
		return false
	}
	call := tsx.Parent(handler)
	callee := tsx.Unreparse(call.Expression())
	if ast.IsIdentifier(callee) {
		return callee.Text() == "serve" || callee.Text() == "listen"
	}
	if !ast.IsPropertyAccessExpression(callee) {
		return false
	}
	switch callee.Name().Text() {
	case "listen":
		return true
	case "on", "once":
		arguments := tsx.Arguments(call)
		return len(arguments) > 1 && ast.IsStringLiteralLike(arguments[0]) && arguments[0].Text() == "listening"
	}
	return false
}

// fileContextReason is "" when nothing about the file itself says that printing is the point.
func fileContextReason(fileSystem vfs.FS, sourceFile *ast.SourceFile, file string) string {
	switch {
	case hasNonProductionName(file):
		return nonProductionNameReason
	case isDevelopmentProgram(sourceFile, file):
		return developmentProgramReason
	case isTestSupport(fileSystem, sourceFile, file):
		return testSupportReason
	case runByToolScriptOnly(fileSystem, sourceFile):
		return toolScriptReason
	case isOperatorProgram(sourceFile):
		return programReason
	case lacksServerProof(fileSystem, sourceFile, file):
		return noServerProofReason
	}
	return harnessReason(fileSystem, sourceFile, file)
}
