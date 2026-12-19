// Port of lib/security/exposure/client-env.ts.
// client-env-secret-exposed: a secret-named environment variable read under a prefix the build
// inlines into the browser bundle (`process.env.NEXT_PUBLIC_*`, `import.meta.env.VITE_*`,
// `$env/static/public`). The prefix, not the code that reads it, decides the exposure, so the
// variable is public wherever it is read; only its name is reported, never a value.
package depsexposure

import (
	"strings"

	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/checker"
	"github.com/microsoft/typescript-go/loadwise/internal/jsre"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/secexposure"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedmisc"
	"github.com/microsoft/typescript-go/loadwise/internal/tsx"
)

const clientEnvRuleId = "client-env-secret-exposed"

// Next.js, Create React App and Expo inline these from `process.env`. Nuxt's `NUXT_PUBLIC_` only
// overrides declared public runtime config, so the prefix alone exposes nothing.
const expoPrefix = "EXPO_PUBLIC_"

var processEnvPrefixes = []string{"NEXT_PUBLIC_", "REACT_APP_", expoPrefix}

// The framework that inlines each `process.env` prefix. Vite replaces `process.env` with an empty
// object, so in a Vite package without that framework the read exposes nothing.
var processEnvFrameworks = map[string]string{
	"NEXT_PUBLIC_": "next",
	"REACT_APP_":   "react-scripts",
	expoPrefix:     "expo",
}

// Vite exposes `VITE_` on `import.meta.env`; Astro replaces it with `PUBLIC_`. SvelteKit keeps
// Vite's prefix there and uses `PUBLIC_` only for its `$env` modules.
const vitePrefix = "VITE_"
const astroPrefix = "PUBLIC_"

var importMetaEnvPrefixes = []string{vitePrefix, astroPrefix}
var svelteKitPublicModules = map[string]bool{"$env/static/public": true, "$env/dynamic/public": true}

const svelteKitPublicPrefix = "PUBLIC_"

// @ngx-env/builder inlines its default `NG_APP_` prefix on both `process.env` and `import.meta.env`.
const ngxEnvPrefix = "NG_APP_"

var allPublicPrefixes = []string{
	"NEXT_PUBLIC_", "REACT_APP_", expoPrefix, vitePrefix, astroPrefix, svelteKitPublicPrefix, ngxEnvPrefix,
}

// The secret word must end the name: `..._DISABLE_PASSWORD_LOGIN` is a flag, `..._PASSWORD` a value.
// Publishable, anon, public, site keys, DSNs and client ids end in other words and stay clean.
var secretNameEnding = jsre.MustCompile(
	`(?:^|_)(?:SECRET(?:_KEY|_TOKEN|_ACCESS_KEY|_ACCESS_TOKEN)?|PASSWORD|PASSWD|PRIVATE_KEY|SERVICE_ROLE(?:_KEY)?|SERVICE_ACCOUNT_KEY|DATABASE_URL)$`, "")

// IsSecretEnvName is isSecretEnvName of client-env.ts.
func IsSecretEnvName(name string) bool {
	return secretNameEnding.Test(name)
}

// exposedPrefix is the first prefix the name starts with whose remainder ends in a secret word; ok is false for
// undefined.
func exposedPrefix(name string, prefixes []string) (prefix string, ok bool) {
	for _, candidate := range prefixes {
		if strings.HasPrefix(name, candidate) && secretNameEnding.Test(name[len(candidate):]) {
			return candidate, true
		}
	}
	return "", false
}

func report(node *ast.Node, name string, prefix string, context *rule.Context) {
	context.Report(
		node,
		clientEnvRuleId,
		"`"+name+"` is a secret-named variable with the browser-exposed `"+prefix+"` prefix, so the build inlines its value into the client bundle where anyone can read it. Keep the secret on the server under a name without the public prefix, and rotate it if it has shipped.",
		"",
		nil,
	)
}

// hasModifierOfKind is `(ts.getModifiers(node) ?? []).some((modifier) => modifier.kind === kind)` for a node that
// can have modifiers (decorators and modifiers synthesized from JSDoc are not TypeScript modifiers).
func hasModifierOfKind(node *ast.Node, kind ast.Kind) bool {
	if !ast.CanHaveModifiers(node) || node.Modifiers() == nil {
		return false
	}
	for _, modifier := range node.Modifiers().Nodes {
		if modifier.Kind == kind && !tsx.IsReparsed(modifier) {
			return true
		}
	}
	return false
}

func isDeclaredAmbient(declaration *ast.Node) bool {
	return ast.GetSourceFileOfNode(declaration).IsDeclarationFile ||
		tsx.FindAncestor(declaration, func(node *ast.Node) bool {
			return hasModifierOfKind(node, ast.KindDeclareKeyword)
		}) != nil
}

// The build replaces only the free `process`: a local `const process` or parameter shadows it, but
// `declare const process: ...` types the global without binding a new one.
func isGlobalProcess(node *ast.Node, typeChecker *checker.Checker) bool {
	if coresyntaxast.IsUnshadowedGlobal(node, "process", typeChecker) {
		return true
	}
	if !ast.IsIdentifier(node) || node.Text() != "process" {
		return false
	}
	symbol := typeChecker.GetSymbolAtLocation(node)
	if symbol == nil {
		return true
	}
	for _, declaration := range symbol.Declarations {
		if !isDeclaredAmbient(declaration) {
			return false
		}
	}
	return true
}

// IsProcessEnv is isProcessEnv of client-env.ts.
func IsProcessEnv(receiver *ast.Node, checker *checker.Checker) bool {
	if !ast.IsPropertyAccessExpression(receiver) || receiver.Name().Text() != "env" {
		return false
	}
	return isGlobalProcess(sharedmisc.UnwrapExpression(receiver.Expression()), checker)
}

// IsImportMetaEnv is isImportMetaEnv of client-env.ts.
func IsImportMetaEnv(receiver *ast.Node) bool {
	if !ast.IsPropertyAccessExpression(receiver) || receiver.Name().Text() != "env" {
		return false
	}
	meta := sharedmisc.UnwrapExpression(receiver.Expression())
	return ast.IsMetaProperty(meta) && meta.AsMetaProperty().KeywordToken == ast.KindImportKeyword && meta.Name().Text() == "meta"
}

// `env` in `import { env } from '$env/dynamic/public'`.
func isSvelteKitPublicEnv(receiver *ast.Node, context *rule.Context) bool {
	if !ast.IsIdentifier(receiver) {
		return false
	}
	symbol := context.Checker.GetSymbolAtLocation(receiver)
	if symbol == nil || len(symbol.Declarations) == 0 {
		return false
	}
	declaration := symbol.Declarations[0]
	return ast.IsImportSpecifier(declaration) && importedFromSvelteKitPublic(declaration)
}

func importedFromSvelteKitPublic(specifier *ast.Node) bool {
	moduleSpecifier := specifier.Parent.Parent.Parent.ModuleSpecifier()
	return ast.IsStringLiteral(moduleSpecifier) && svelteKitPublicModules[moduleSpecifier.Text()]
}

// envPrefixSet names which of the prefix lists prefixesFor chose: the TS compares the lists by identity.
type envPrefixSet int

const (
	envPrefixesNone envPrefixSet = iota
	envPrefixesProcessEnv
	envPrefixesImportMetaEnv
	envPrefixesSvelteKit
)

func prefixesFor(receiver *ast.Node, context *rule.Context) (envPrefixSet, []string) {
	if IsProcessEnv(receiver, context.Checker) {
		return envPrefixesProcessEnv, processEnvPrefixes
	}
	if IsImportMetaEnv(receiver) {
		return envPrefixesImportMetaEnv, importMetaEnvPrefixes
	}
	if isSvelteKitPublicEnv(receiver, context) {
		return envPrefixesSvelteKit, []string{svelteKitPublicPrefix}
	}
	return envPrefixesNone, nil
}

var notedKeys = rule.NewKey[map[string]bool]("depsexposure.notedKeys")

// noteOnce is noteOnce of lib/shared/reporting/coverage-notes.ts: one line on stderr per key.
// TODO(F-scan-program): Node keeps noteOnce; the engine reply carries the notes of the program, and Node prints each
// distinct line once.
func noteOnce(context *rule.Context, key string, message string) {
	noted := notedKeys.InProgram(context.Program, func() map[string]bool { return map[string]bool{} })
	if noted[key] {
		return
	}
	noted[key] = true
	context.Program.Note(message)
}

// CheckEnvRead is checkEnvRead of client-env.ts (Namespace.checkEnvRead). The node is a PropertyAccessExpression or
// ElementAccessExpression.
func CheckEnvRead(node *ast.Node, context *rule.Context) {
	// `process.env[name]` with a variable key names nothing the build can inline.
	name, hasName := coresyntaxast.StaticMemberName(node)
	if !hasName {
		return
	}
	if _, exposed := exposedPrefix(name, allPublicPrefixes); !exposed {
		return
	}
	receiver := sharedmisc.UnwrapExpression(node.Expression())
	if strings.HasPrefix(name, ngxEnvPrefix) {
		isEnv := IsProcessEnv(receiver, context.Checker) || IsImportMetaEnv(receiver)
		fileName := context.File.FileName()
		if !isEnv || !secexposure.ProjectDeclares(context.FS(), fileName, "@ngx-env/builder") {
			return
		}
		match := secexposure.NgxEnvPrefixMatch(context.FS(), fileName, name)
		if match == secexposure.PrefixMatchMatches {
			report(node, name, ngxEnvPrefix, context)
		}
		if match == secexposure.PrefixMatchUnknown {
			noteOnce(
				context,
				"ngx-env-prefix:"+fileName,
				"Note: Could not determine Angular client environment exposure in "+fileName+" from the configured build prefix.",
			)
		}
		return
	}
	prefixSet, prefixes := prefixesFor(receiver, context)
	if prefixes == nil {
		return
	}
	prefix, found := exposedPrefix(name, prefixes)
	if !found {
		return
	}
	if prefix == expoPrefix && !expoInlines(node) {
		return
	}
	if prefixSet == envPrefixesImportMetaEnv && !exposedByBuildTool(prefix, context) {
		return
	}
	if prefixSet == envPrefixesProcessEnv && !inlinedOutsideVite(prefix, context) {
		return
	}
	report(node, name, prefix, context)
}

// babel-preset-expo inlines `process.env.EXPO_PUBLIC_X` and `process.env['EXPO_PUBLIC_X']`, but not a
// template key, which stays undefined in the app.
func expoInlines(node *ast.Node) bool {
	if ast.IsPropertyAccessExpression(node) {
		return true
	}
	key := tsx.Unreparse(node.AsElementAccessExpression().ArgumentExpression)
	for ast.IsParenthesizedExpression(key) {
		key = tsx.Unreparse(key.Expression())
	}
	return ast.IsStringLiteral(key)
}

func inlinedOutsideVite(prefix string, context *rule.Context) bool {
	fileName := context.File.FileName()
	framework, hasFramework := processEnvFrameworks[prefix]
	return !secexposure.ProjectDeclares(context.FS(), fileName, "vite") ||
		(hasFramework && secexposure.ProjectDeclares(context.FS(), fileName, framework))
}

// Read only after a secret-named match, so ordinary env reads never touch package.json.
func exposedByBuildTool(prefix string, context *rule.Context) bool {
	isAstro := secexposure.ProjectDeclares(context.FS(), context.File.FileName(), "astro")
	if isAstro {
		return prefix == astroPrefix
	}
	return prefix == vitePrefix
}

// CheckImportSpecifier is checkImportSpecifier of client-env.ts (Namespace.checkImportSpecifier).
// `import { PUBLIC_STRIPE_SECRET_KEY } from '$env/static/public'`.
func CheckImportSpecifier(specifier *ast.Node, context *rule.Context) {
	// `import type` is erased, so no value reaches the browser through it.
	if specifier.AsImportSpecifier().IsTypeOnly || specifier.Parent.Parent.IsTypeOnly() {
		return
	}
	if !importedFromSvelteKitPublic(specifier) {
		return
	}
	nameNode := specifier.PropertyName()
	if nameNode == nil {
		nameNode = specifier.Name()
	}
	name := nameNode.Text()
	if prefix, found := exposedPrefix(name, []string{svelteKitPublicPrefix}); found {
		report(specifier, name, prefix, context)
	}
}
