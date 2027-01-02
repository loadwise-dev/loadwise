// What keeps an attacker from guessing a password or a code without end when no rate-limit package is applied to the
// route: a counter or a lockout in the code that runs, a CAPTCHA, a guard installed for every request, or a limit in
// the proxy configuration kept next to the code. Any of them withholds the proof of auth-route-without-rate-limit.
package authcryptoplaintext

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/queryloopsguard"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/injection"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/perfanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var (
	// Names of a limiter, a CAPTCHA, a counter of attempts or a lock. `incr` is how a counter is kept in Redis.
	attemptBoundName = jsre.MustCompile(`rate_?limit|limiter|throttl|slow_?down|brute|captcha|turnstile|arcjet|attempt|lock_?out|(?<![bn])locked|lock_?until|blocked_?until|too_?many|retry_?count|(?:failed|failure)_?\w*count|failed_?logins?$|^incr(?:by)?$`, "i")
	// A query or a key names the same in a string. A log line such as `Failed login attempt` bounds nothing.
	attemptBoundText = jsre.MustCompile(`captcha|rate_?limit|\w_attempts|(?<![bn])locked_|_until\b|failed_(?:login|count)|too many`, "i")

	// A reset or registration compares no guessable secret of an existing account, setting up a second factor belongs
	// to a signed-in user, and an internal route is not served to attackers.
	unguessedRoute = jsre.MustCompile(`(?:^|[^a-z])(?:internal|forgot|reset|register|sign-?up|set-?up|enrol|enable|disable|activate|regenerate|confirm)`, "i")

	requestWideCall   = jsre.MustCompile(`\.(?:use|apply|addHook|useGlobalGuards|useGlobalInterceptors)\s*\(|APP_GUARD|APP_INTERCEPTOR`, "")
	requestWideMethod = map[string]bool{"use": true, "apply": true, "addHook": true, "useGlobalGuards": true, "useGlobalInterceptors": true}

	proxyConfigName = jsre.MustCompile(`\.conf(?:\.template)?$|^caddyfile|nginx|traefik|ingress|haproxy|envoy|kong|gateway|compose`, "i")
	sourceCodeName  = jsre.MustCompile(`\.(?:[cm]?[jt]sx?|map|md|snap)$`, "i")
	proxyLimit      = jsre.MustCompile(`limit_req\b|rate[-_]?limit|limit-rp[sm]|limit-connections`, "i")
	unreadFolder    = jsre.MustCompile(`^(?:\.|node_modules$|dist$|build$|src$|tests?$|public$|coverage$)`, "i")
)

const (
	attemptSearchDepth   = 4
	maxProxyFolderDepth  = 3
	maxProxyFoldersRead  = 300
	tooManyRequestStatus = "429"
)

var (
	requestWideBounds = rule.NewKey[bool]("authcryptoplaintext.requestWideBounds")
	proxyBounds       = rule.NewKey[bool]("authcryptoplaintext.proxyBounds")
)

// attemptsAreBounded reads the route itself: its path and the code it runs.
func attemptsAreBounded(node *ast.Node, options UnlimitedReportOptions, context *model.SecurityRuleContext) bool {
	routePath := options.RoutePath
	if options.FrameworkRoute && routePath == "" {
		routePath = ScopedPath(context.FS(), ast.GetSourceFileOfNode(node))
	}
	return unguessedRoute.Test(routePath) || boundsAttempts(options.Handlers, context.Checker)
}

// projectLimitsRequests reads what the rest of the project puts in front of every route, once per program.
func projectLimitsRequests(node *ast.Node, context *model.SecurityRuleContext) bool {
	return requestWideBounds.InProgram(context.Program, func() bool { return boundsEveryRequest(context) }) ||
		proxyBounds.InProgram(context.Program, func() bool {
			return proxyLimitsRequests(context.FS(), ast.GetSourceFileOfNode(node).FileName())
		})
}

type attemptSearch struct {
	checker *checker.Checker
	visited map[*ast.Node]bool
}

// boundsAttempts reports whether a handler, its decorators or a project function they run limits or counts attempts.
func boundsAttempts(handlers []*ast.Node, typeChecker *checker.Checker) bool {
	search := attemptSearch{checker: typeChecker, visited: map[*ast.Node]bool{}}
	for _, handler := range handlers {
		if search.inReference(handler, 0) {
			return true
		}
		if !ast.IsMethodDeclaration(handler) {
			continue
		}
		for _, decorator := range append(append([]*ast.Node{}, decoratorsOf(handler)...), decoratorsOf(tsx.Parent(handler))...) {
			if search.inArguments(decorator.Expression(), 0) {
				return true
			}
		}
	}
	return false
}

// inCode looks at the names, texts and status codes below the node, and at the project functions it calls.
func (search attemptSearch) inCode(node *ast.Node, depth int) bool {
	switch {
	case node == nil || search.visited[node]:
		return false
	case ast.IsIdentifier(node):
		return attemptBoundName.Test(node.Text())
	case ast.IsStringLiteralLike(node) || ast.IsTemplateLiteralToken(node):
		return attemptBoundText.Test(node.Text())
	case ast.IsNumericLiteral(node):
		return node.Text() == tooManyRequestStatus
	case ast.IsFunctionLike(node):
		search.visited[node] = true
	case ast.IsCallExpression(node) && depth < attemptSearchDepth:
		if signature := search.checker.GetResolvedSignature(node); signature != nil && search.inCode(projectFunction(signature.Declaration()), depth+1) {
			return true
		}
	}
	return tsx.ForEachChildUntil(node, func(child *ast.Node) bool { return search.inCode(child, depth) })
}

// inReference also reads the function, class or value a name stands for.
func (search attemptSearch) inReference(node *ast.Node, depth int) bool {
	if search.inCode(node, depth) {
		return true
	}
	if depth >= attemptSearchDepth {
		return false
	}
	if ast.IsNewExpression(node) {
		return search.inReference(node.Expression(), depth)
	}
	return search.inCode(projectDeclaration(node, search.checker), depth+1)
}

func (search attemptSearch) inArguments(call *ast.Node, depth int) bool {
	if call == nil || !ast.IsCallExpression(call) {
		return false
	}
	for _, argument := range tsx.Arguments(call) {
		if search.inReference(argument, depth) {
			return true
		}
	}
	return false
}

func projectFunction(declaration *ast.Node) *ast.Node {
	if declaration == nil || !ast.IsFunctionLike(declaration) || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return nil
	}
	return declaration
}

// projectDeclaration is the function, class or initializer a name or member stands for, following imports.
func projectDeclaration(node *ast.Node, typeChecker *checker.Checker) *ast.Node {
	if node == nil || (!ast.IsIdentifier(node) && !ast.IsPropertyAccessExpression(node)) {
		return nil
	}
	symbol := perfanalysis.ResolvedSymbol(node, typeChecker)
	if symbol == nil {
		return nil
	}
	declaration := firstDeclaration(symbol)
	if declaration == nil || !queryloopsguard.IsProjectSource(ast.GetSourceFileOfNode(declaration)) {
		return nil
	}
	if ast.IsVariableDeclaration(declaration) || ast.IsPropertyAssignment(declaration) || ast.IsPropertyDeclaration(declaration) {
		return declaration.Initializer()
	}
	if ast.IsFunctionLike(declaration) || ast.IsClassDeclaration(declaration) {
		return declaration
	}
	return nil
}

// boundsEveryRequest reads what the project installs for every request: `app.use(protect)`, a Nest guard or a
// framework's middleware file. Which routes it covers is not decided here, so it withholds the proof for all of them.
func boundsEveryRequest(context *model.SecurityRuleContext) bool {
	search := attemptSearch{checker: context.Checker, visited: map[*ast.Node]bool{}}
	for _, source := range injection.FrameworkMiddlewareFiles(context.Program.TS) {
		if search.inCode(source.AsNode(), 0) {
			return true
		}
	}
	var installs func(node *ast.Node) bool
	installs = func(node *ast.Node) bool {
		if ast.IsCallExpression(node) {
			if name, _ := secexposure.MethodName(node); requestWideMethod[name] && search.inArguments(node, 0) {
				return true
			}
		}
		if ast.IsPropertyAssignment(node) {
			if key, _ := secexposure.PropertyKeyName(node.Name()); key == "useClass" && search.inReference(node.Initializer(), 0) {
				return true
			}
		}
		return tsx.ForEachChildUntil(node, installs)
	}
	for _, source := range context.Program.TS.GetSourceFiles() {
		if queryloopsguard.IsProjectSource(source) && requestWideCall.Test(source.Text()) && installs(source.AsNode()) {
			return true
		}
	}
	return false
}

// proxyLimitsRequests looks for a limit in the nginx, Traefik, ingress or similar configuration of the repository.
func proxyLimitsRequests(fileSystem vfs.FS, fileName string) bool {
	folders := []string{repositoryFolder(fileSystem, tspath.GetDirectoryPath(fileName))}
	for depth, read := 0, 0; depth <= maxProxyFolderDepth; depth++ {
		below := []string{}
		for _, folder := range folders {
			if read++; read > maxProxyFoldersRead {
				return false
			}
			entries := fileSystem.GetAccessibleEntries(folder)
			if slices.ContainsFunc(entries.Files, func(name string) bool { return limitsInProxyFile(fileSystem, folder, name) }) {
				return true
			}
			below = append(below, readableFolders(folder, entries.Directories)...)
		}
		folders = below
	}
	return false
}

func limitsInProxyFile(fileSystem vfs.FS, folder, name string) bool {
	if !proxyConfigName.Test(name) || sourceCodeName.Test(name) {
		return false
	}
	text, found := fileSystem.ReadFile(tspath.CombinePaths(folder, name))
	return found && proxyLimit.Test(text)
}

func readableFolders(parent string, names []string) []string {
	folders := []string{}
	for _, name := range names {
		if !unreadFolder.Test(name) {
			folders = append(folders, tspath.CombinePaths(parent, name))
		}
	}
	return folders
}

// repositoryFolder is the nearest folder with `.git`, or the start when there is none.
func repositoryFolder(fileSystem vfs.FS, start string) string {
	for folder := start; ; {
		marker := tspath.CombinePaths(folder, ".git")
		if fileSystem.DirectoryExists(marker) || fileSystem.FileExists(marker) {
			return folder
		}
		parent := tspath.GetDirectoryPath(folder)
		if parent == folder || strings.TrimSuffix(parent, "/") == "" {
			return start
		}
		folder = parent
	}
}
