// Port of lib/security/auth-crypto/rate-limit-middleware.ts.
//
// Rate limits applied in framework middleware: Next `middleware.ts`/`proxy.ts`, SvelteKit
// `hooks.server.ts`, Nuxt `server/middleware/**` and `nuxt-security`, Adonis `start/kernel.ts`. Such a
// limit cannot be tied to one route, so it covers every file-routed or Adonis route of the project.
package injection

import (
	"regexp"
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/compiler"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/rules/perf/queryloopsguard"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

// Next runs `middleware.ts`/`proxy.ts` only beside its `app` or `pages` directory, and SvelteKit runs
// `hooks.server.ts` only beside its `routes` directory.
var (
	nextMiddleware     = jsre.MustCompile(`^(.*\/)(?:middleware|proxy)\.[cm]?[jt]sx?$`, "")
	svelteKitHooks     = jsre.MustCompile(`^(.*\/)hooks\.server(?:\/index)?\.[cm]?[jt]s$`, "")
	anywhereMiddleware = jsre.MustCompile(`(?:^|\/)(?:server\/middleware\/.+|start\/kernel)\.[cm]?[jt]s$`, "")
	nuxtConfigFile     = jsre.MustCompile(`(?:^|\/)nuxt\.config\.[cm]?[jt]s$`, "")
	// Names of limiters and the calls that enforce them: `ratelimit.limit(...)`, `limiter.consume(...)`,
	// `checkRateLimit(...)`, `throttle(...)`. Go's regexp: the pattern has no `\s \d \w \b .` and no lookaround.
	// The `s` of `slow` is spelled `[sS]` outside the case-insensitive group: Go's `(?i)s` also matches U+017F, which
	// JavaScript's `/i` does not.
	limiterWord = regexp.MustCompile(`(?i:rate-?limit|limiter|throttl)|[sS](?i:low-?down)`)
)

// A call whose callee names a limiter, so an unused import, a bare `new` or a comment does not count.
func callsLimiter(source *ast.SourceFile) bool {
	if !limiterWord.MatchString(source.Text()) {
		return false
	}
	found := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if found {
			return
		}
		if ast.IsCallExpression(node) && limiterWord.MatchString(tsx.Text(source, tsx.Unreparse(node.Expression()))) {
			found = true
		} else {
			tsx.ForEachChild(node, visit)
		}
	}
	visit(source.AsNode())
	return found
}

// propertyName is the name of a property assignment with an identifier name; ok is false where the TypeScript
// returns undefined.
func propertyName(node *ast.Node) (name string, ok bool) {
	if node != nil && ast.IsPropertyAssignment(node) && ast.IsIdentifier(node.Name()) {
		return node.Name().Text(), true
	}
	return "", false
}

// propertyNameIs is `propertyName(node) === name`.
func propertyNameIs(node *ast.Node, name string) bool {
	text, ok := propertyName(node)
	return ok && text == name
}

// nuxt-security in the `modules` list turns its `rateLimiter` on unless `security.rateLimiter` is
// `false`.
func nuxtSecurityLimits(source *ast.SourceFile) bool {
	enabled := false
	turnedOff := false
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if ast.IsStringLiteral(node) && node.Text() == "nuxt-security" {
			if parent := tsx.Parent(node); parent != nil && ast.IsArrayLiteralExpression(parent) {
				enabled = enabled || propertyNameIs(tsx.Parent(parent), "modules")
			}
		}
		if propertyNameIs(node, "rateLimiter") &&
			ast.IsPropertyAssignment(node) &&
			tsx.Unreparse(node.Initializer()).Kind == ast.KindFalseKeyword {
			turnedOff = turnedOff || propertyNameIs(tsx.Parent(tsx.Parent(node)), "security")
		}
		tsx.ForEachChild(node, visit)
	}
	visit(source.AsNode())
	return enabled && !turnedOff
}

// `<directory>/middleware.ts` counts when the project has `<directory>/app/` or `<directory>/pages/`.
func isFrameworkMiddleware(fileName string, projectFiles []string) bool {
	if anywhereMiddleware.Test(fileName) {
		return true
	}
	if next := firstGroup(nextMiddleware, fileName); next != "" {
		for _, file := range projectFiles {
			if strings.HasPrefix(file, next+"app/") || strings.HasPrefix(file, next+"pages/") {
				return true
			}
		}
	}
	hooks := firstGroup(svelteKitHooks, fileName)
	if hooks == "" {
		return false
	}
	for _, file := range projectFiles {
		if strings.HasPrefix(file, hooks+"routes/") {
			return true
		}
	}
	return false
}

// firstGroup is `pattern.exec(text)?.[1]` where the TypeScript only reads it for truthiness: "" for no match or an
// empty group.
func firstGroup(pattern *jsre.Regexp, text string) string {
	match := pattern.Exec(text)
	if match == nil {
		return ""
	}
	group, _ := match.Group(1)
	return group
}

func appliesFrameworkLimit(source *ast.SourceFile, projectFiles []string) bool {
	fileName := system.NormalizeSlashes(source.FileName())
	if nuxtConfigFile.Test(fileName) {
		return nuxtSecurityLimits(source)
	}
	return isFrameworkMiddleware(fileName, projectFiles) && callsLimiter(source)
}

func projectSources(program *compiler.Program) []*ast.SourceFile {
	sources := []*ast.SourceFile{}
	for _, source := range program.GetSourceFiles() {
		if queryloopsguard.IsProjectSource(source) {
			sources = append(sources, source)
		}
	}
	return sources
}

func projectFileNames(sources []*ast.SourceFile) []string {
	names := make([]string, len(sources))
	for index, source := range sources {
		names[index] = system.NormalizeSlashes(source.FileName())
	}
	return names
}

// limitedPrograms is the `limitedPrograms` WeakMap of the TypeScript, kept with the program.
var limitedPrograms = rule.NewKey[bool]("injection.limitedPrograms")

// FrameworkMiddlewareLimited is cached per program in the TypeScript (limitedPrograms WeakMap): some framework
// middleware file of the project applies a rate limit.
func FrameworkMiddlewareLimited(program *compiler.Program) bool {
	return limitedPrograms.InProgram(rule.ProgramOf(program), func() bool {
		sources := projectSources(program)
		projectFiles := projectFileNames(sources)
		for _, source := range sources {
			if appliesFrameworkLimit(source, projectFiles) {
				return true
			}
		}
		return false
	})
}

// FrameworkMiddlewareFiles returns the project's framework middleware files, for a protection that is recognised by
// declaration rather than by a limiter's name.
func FrameworkMiddlewareFiles(program *compiler.Program) []*ast.SourceFile {
	sources := projectSources(program)
	projectFiles := projectFileNames(sources)
	files := []*ast.SourceFile{}
	for _, source := range sources {
		if isFrameworkMiddleware(system.NormalizeSlashes(source.FileName()), projectFiles) {
			files = append(files, source)
		}
	}
	return files
}
