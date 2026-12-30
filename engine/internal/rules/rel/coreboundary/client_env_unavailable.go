// vite-env-missing-prefix and expo-env-missing-prefix: an env variable the build never puts in the
// bundle, so the read is always undefined. Vite fills `import.meta.env` with `VITE_` (or `envPrefix`)
// variables plus its built-ins, in client and SSR code alike; Expo's Babel preset inlines only
// `process.env.EXPO_PUBLIC_*` and its own `EXPO_*` built-ins into the app.
package coreboundary

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	resource "github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/sec/depsexposure"
	boundary "github.com/loadwise-dev/loadwise/engine/internal/shared/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coreresource"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/relmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/secexposure"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type envRead struct {
	name string
	at   *ast.Node
}

type project struct {
	directory string
	manifest  secexposure.Manifest
}

const configLimit = 256 * 1024

// Tool configs such as vite.config.ts and app.config.ts run in Node, not in the bundle.
var clientEnvUnavailableConfigFile = jsre.MustCompile(`\.config\.[cm]?[jt]s$`, "")

// Vite tries these in this order.
var viteConfigNames = []string{
	"vite.config.js", "vite.config.mjs", "vite.config.ts", "vite.config.cjs", "vite.config.mts", "vite.config.cts",
}

var viteBuiltInName = jsre.MustCompile(`^(?:MODE|DEV|PROD|SSR|BASE_URL)$`, "")

// Names a tool adds to `import.meta.env` when the project installs it.
var toolEnvNames = []struct {
	name *jsre.Regexp
	tool func(string) bool
}{
	{jsre.MustCompile(`^LEGACY$`, ""), func(dependency string) bool { return dependency == "@vitejs/plugin-legacy" }},
	{jsre.MustCompile(`^VITEST(?:_.*)?$`, ""), func(dependency string) bool { return dependency == "vitest" }},
	{jsre.MustCompile(`^STORYBOOK_`, ""), func(dependency string) bool {
		return dependency == "storybook" || strings.HasPrefix(dependency, "@storybook/")
	}},
}

// Frameworks that serve `import.meta.env` themselves or add their own prefix to it.
var viteEnvFrameworks = []string{
	"astro", "nuxt", "@builder.io/qwik", "@qwik.dev/core", "@solidjs/start",
	"vinxi", "waku", "electron-vite", "vike", "vite-plugin-ssr",
}

// Plugins that copy more variables onto `import.meta.env` or `process.env`.
var envInjectingDependency = jsre.MustCompile(`(?:^(?:@[\w.-]+\/)?(?:vite-plugin|unplugin|babel-plugin)-[\w-]*env)|import-meta-env`, "i")

// A config that defines the whole `import.meta.env` object can publish any name.
// babel-preset-expo 58 inlines these itself; any other `EXPO_` name needs the public prefix.
var expoBuiltInName = jsre.MustCompile(`^(?:EXPO_OS|EXPO_SERVER|EXPO_BASE_URL|EXPO_ROUTER_\w+)$`, "")

const expoPublicPrefix = "EXPO_PUBLIC_"

var expoAppModule = jsre.MustCompile(`^(?:react-native(?:\/|$)|expo(?:-[\w-]+)?(?:\/|$)|@expo\/)`, "")

// Expo Router API routes, middleware and the static HTML shell run in Node with the full environment.
var expoServerFile = jsre.MustCompile(`\+(?:api|middleware|html)\.[cm]?[jt]sx?$|\.server\.[cm]?[jt]sx?$`, "")

// The Babel config files @babel/core 7 loads (root and file-relative); Expo's loader reads them all.
var babelConfigNames = []string{
	"babel.config.js", "babel.config.cjs", "babel.config.mjs", "babel.config.json", "babel.config.cts", "babel.config.ts", "babel.config.mts",
	".babelrc", ".babelrc.js", ".babelrc.cjs", ".babelrc.mjs", ".babelrc.json", ".babelrc.cts",
}
var babelEnvPlugin = jsre.MustCompile(`environment-variables|dotenv`, "")

// Every source file of a project reads the same configs, so each is read and parsed once per scan.
var viteConfigCache = rule.NewKey[*rule.Memo[string, *boundary.ViteEnvConfig]]("R-rel-core-boundary.viteConfigCache")
var babelConfigCache = rule.NewKey[*rule.Memo[string, bool]]("R-rel-core-boundary.babelConfigCache")

func nearestProject(fileSystem vfs.FS, fileName string) *project {
	var nearest *project
	secexposure.NearestManifestAnswer(fileSystem, fileName, func(manifest secexposure.Manifest, directory string) (bool, bool) {
		nearest = &project{directory, manifest}
		return true, true
	})
	return nearest
}

// Only a missing file permits falling back to another config or the tool's defaults.
// A nil text with found=true is null, whereas found=false is undefined.
func readConfigFile(fileSystem vfs.FS, directory, name string) (text *string, found bool) {
	path := tspath.CombinePaths(directory, name)
	metadata := fileSystem.Stat(path)
	if metadata == nil {
		return nil, fileSystem.FileExists(path) || fileSystem.DirectoryExists(path)
	}
	if !metadata.Mode().IsRegular() || metadata.Size() > configLimit {
		return nil, true
	}
	// TODO(F-scan-program): supply raw bytes and distinguish ENOENT from other stat failures for readBoundedFixText.
	contents, ok := fileSystem.ReadFile(path)
	if !ok || int64(len(contents)) > metadata.Size() || !utf8.ValidString(contents) {
		return nil, true
	}
	return &contents, true
}

func workspaceOf(fileSystem vfs.FS, member *project) *project {
	var workspace *project
	secexposure.NearestManifestAnswer(fileSystem, member.directory, func(manifest secexposure.Manifest, directory string) (bool, bool) {
		if !sharedcore.IsWorkspaceMember(fileSystem, directory, member.directory) {
			return false, false
		}
		workspace = &project{directory, manifest}
		return true, true
	})
	return workspace
}

func readConfig(fileSystem vfs.FS, directory string, names []string) (*string, bool) {
	for _, name := range names {
		if text, found := readConfigFile(fileSystem, directory, name); found {
			return text, true
		}
	}
	return nil, false
}

func projectViteConfig(fileSystem vfs.FS, member *project) *boundary.ViteEnvConfig {
	local, found := readConfig(fileSystem, member.directory, viteConfigNames)
	if found && local == nil {
		return nil
	}
	if local != nil {
		return boundary.ReadViteEnvConfig(*local)
	}
	config := boundary.ReadViteEnvConfig("")
	if config == nil {
		return nil
	}
	workspace := workspaceOf(fileSystem, member)
	if workspace == nil {
		return config
	}
	shared, found := readConfig(fileSystem, workspace.directory, viteConfigNames)
	if !found {
		return config
	}
	if shared == nil {
		return nil
	}
	root := boundary.ReadViteEnvConfig(*shared)
	if root == nil {
		return nil
	}
	// A workspace member can run from its own folder or use the root config.
	prefixes := jskit.NewSet(config.Prefixes...)
	for _, prefix := range root.Prefixes {
		prefixes.Add(prefix)
	}
	return &boundary.ViteEnvConfig{Prefixes: prefixes.Values(), DefinedNames: root.DefinedNames}
}

func mayInjectBabelEnv(fileSystem vfs.FS, member *project) bool {
	// Manifest objects are Go maps. Key order cannot affect this substring test.
	encoded, _ := json.Marshal(member.manifest["babel"])
	if babelEnvPlugin.Test(string(encoded)) {
		return true
	}
	for _, name := range babelConfigNames {
		if text, found := readConfigFile(fileSystem, member.directory, name); found && (text == nil || babelEnvPlugin.Test(*text)) {
			return true
		}
	}
	return false
}

func declaresAny(manifest secexposure.Manifest, names []string) bool {
	for _, name := range names {
		if _, declared := secexposure.DeclaredRange(manifest, name); declared {
			return true
		}
	}
	return false
}

func declaresEnvPlugin(manifest secexposure.Manifest) bool {
	for _, field := range []string{"dependencies", "devDependencies"} {
		dependencies, _ := manifest[field].(map[string]any)
		for name := range dependencies {
			if envInjectingDependency.Test(name) {
				return true
			}
		}
	}
	return false
}

func isWriteTarget(node *ast.Node) bool {
	parent := tsx.Parent(node)
	return ast.IsBinaryExpression(parent) && tsx.Unreparse(parent.AsBinaryExpression().Left) == node && coreresource.IsAssignmentOperator(parent.AsBinaryExpression().OperatorToken.Kind)
}

// `env.NAME`, `env['NAME']` and `const { NAME } = env`, where `isEnv` recognises `env`.
func envReadsIn(node *ast.Node, isEnv func(*ast.Node) bool) []envRead {
	if ast.IsPropertyAccessExpression(node) || ast.IsElementAccessExpression(node) {
		name, known := coresyntaxast.StaticMemberName(node)
		if !known || isWriteTarget(node) || !isEnv(sharedmisc.UnwrapExpression(tsx.Unreparse(node.Expression()))) {
			return nil
		}
		return []envRead{{name, node}}
	}
	if !ast.IsVariableDeclaration(node) || node.Initializer() == nil || !ast.IsObjectBindingPattern(node.Name()) {
		return nil
	}
	if !isEnv(sharedmisc.UnwrapExpression(tsx.Unreparse(node.Initializer()))) {
		return nil
	}
	var reads []envRead
	for _, element := range node.Name().Elements() {
		key := element.PropertyNameOrName()
		if element.AsBindingElement().DotDotDotToken == nil && key != nil && (ast.IsIdentifier(key) || ast.IsStringLiteralLike(key)) {
			reads = append(reads, envRead{key.Text(), element})
		}
	}
	return reads
}

func collectReads(sourceFile *ast.SourceFile, isEnv func(*ast.Node) bool) []envRead {
	var reads []envRead
	relmisc.WalkNodes(sourceFile.AsNode(), func(node *ast.Node) bool {
		reads = append(reads, envReadsIn(node, isEnv)...)
		return false
	}, nil)
	return reads
}

func isSetByInstalledTool(fileSystem vfs.FS, name, fileName string) bool {
	for _, entry := range toolEnvNames {
		if entry.name.Test(name) {
			return secexposure.ProjectOrWorkspaceDeclares(fileSystem, fileName, entry.tool)
		}
	}
	return false
}

func checkViteReads(context *rule.Context, file string) []*rule.Finding {
	if !strings.Contains(context.File.Text(), "import.meta.env") {
		return nil
	}
	candidates := slices.DeleteFunc(collectReads(context.File, depsexposure.IsImportMetaEnv), func(read envRead) bool {
		return viteBuiltInName.Test(read.name)
	})
	if len(candidates) == 0 {
		return nil
	}
	fileSystem := context.FS()
	member := nearestProject(fileSystem, context.FileName())
	if member == nil || !secexposure.ProjectOrWorkspaceDeclares(fileSystem, context.FileName(), func(name string) bool { return name == "vite" }) {
		return nil
	}
	if declaresAny(member.manifest, viteEnvFrameworks) || declaresEnvPlugin(member.manifest) {
		return nil
	}
	cache := viteConfigCache.InScan(context.Scan, func() *rule.Memo[string, *boundary.ViteEnvConfig] {
		return new(rule.Memo[string, *boundary.ViteEnvConfig])
	})
	config := cache.Get(member.directory, func() *boundary.ViteEnvConfig { return projectViteConfig(fileSystem, member) })
	if config == nil {
		return nil
	}

	labels := make([]string, len(config.Prefixes))
	for index, prefix := range config.Prefixes {
		labels[index] = "`" + prefix + "`"
	}
	prefixList := strings.Join(labels, ", ")
	var findings []*rule.Finding
	for _, candidate := range candidates {
		name := candidate.name
		if slices.ContainsFunc(config.Prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) || config.DefinedNames.Has(name) || isSetByInstalledTool(fileSystem, name, context.FileName()) {
			continue
		}
		findings = append(findings, coreresource.FindingAt(context.File, file, candidate.at, "vite-env-missing-prefix",
			"`import.meta.env."+name+"` is always undefined: Vite puts only variables starting with "+prefixList+" and its built-ins (MODE, DEV, PROD, SSR, BASE_URL) on import.meta.env, in client and SSR code alike. Read server-only values through the server runtime instead, and add the prefix only if the value is safe to publish to every visitor."))
	}
	return findings
}

func importsExpoApp(sourceFile *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		if !ast.IsImportDeclaration(statement) {
			continue
		}
		declaration := statement.AsImportDeclaration()
		if ast.IsStringLiteral(declaration.ModuleSpecifier) && expoAppModule.Test(declaration.ModuleSpecifier.Text()) && resource.IsRuntimeImport(statement) {
			return true
		}
	}
	return false
}

func hasUseServerDirective(sourceFile *ast.SourceFile) bool {
	for _, statement := range tsx.Statements(sourceFile.AsNode()) {
		// Type declarations disappear before the directive prologue is evaluated.
		if ast.IsTypeAliasDeclaration(statement) || ast.IsInterfaceDeclaration(statement) ||
			ast.IsImportDeclaration(statement) && !resource.IsRuntimeImport(statement) || tsx.HasModifier(statement, ast.KindDeclareKeyword) {
			continue
		}
		if !ast.IsExpressionStatement(statement) || !ast.IsStringLiteral(tsx.Unreparse(statement.Expression())) {
			return false
		}
		if tsx.Unreparse(statement.Expression()).Text() == "use server" {
			return true
		}
	}
	return false
}

func checkExpoReads(context *rule.Context, file string) []*rule.Finding {
	if !strings.Contains(context.File.Text(), "process") || expoServerFile.Test(file) || !importsExpoApp(context.File) {
		return nil
	}
	if hasUseServerDirective(context.File) {
		return nil
	}
	isEnv := func(receiver *ast.Node) bool { return depsexposure.IsProcessEnv(receiver, context.Checker) }
	candidates := slices.DeleteFunc(collectReads(context.File, isEnv), func(read envRead) bool { return !isUninlinedExpoRead(read) })
	if len(candidates) == 0 {
		return nil
	}
	fileSystem := context.FS()
	member := nearestProject(fileSystem, context.FileName())
	if member == nil || !secexposure.ProjectOrWorkspaceDeclares(fileSystem, context.FileName(), func(name string) bool { return name == "expo" }) {
		return nil
	}
	if _, declared := secexposure.DeclaredRange(member.manifest, "next"); declared || declaresEnvPlugin(member.manifest) {
		return nil
	}
	cache := babelConfigCache.InScan(context.Scan, func() *rule.Memo[string, bool] { return new(rule.Memo[string, bool]) })
	if cache.Get(member.directory, func() bool {
		if mayInjectBabelEnv(fileSystem, member) {
			return true
		}
		workspace := workspaceOf(fileSystem, member)
		return workspace != nil && mayInjectBabelEnv(fileSystem, workspace)
	}) {
		return nil
	}
	var findings []*rule.Finding
	for _, candidate := range candidates {
		findings = append(findings, coreresource.FindingAt(context.File, file, candidate.at, "expo-env-missing-prefix", expoMessage(candidate.name)))
	}
	return findings
}

func hasDefiniteFallback(initializer *ast.Node) bool {
	if initializer == nil {
		return false
	}
	value := sharedmisc.UnwrapExpression(tsx.Unreparse(initializer))
	if ast.IsPrefixUnaryExpression(value) {
		unary := value.AsPrefixUnaryExpression()
		return (unary.Operator == ast.KindPlusToken || unary.Operator == ast.KindMinusToken) && ast.IsNumericLiteral(sharedmisc.UnwrapExpression(tsx.Unreparse(unary.Operand)))
	}
	return ast.IsStringLiteralLike(value) || ast.IsNumericLiteral(value) || ast.IsObjectLiteralExpression(value) || ast.IsArrayLiteralExpression(value) ||
		value.Kind == ast.KindTrueKeyword || value.Kind == ast.KindFalseKeyword || value.Kind == ast.KindNullKeyword
}

// A public name is inlined when read as a member; a destructured one is filled only by the dev server.
// A template key (`process.env[`EXPO_PUBLIC_X`]`) is left alone: whether it is inlined is unverified.
func isUninlinedExpoRead(read envRead) bool {
	if ast.IsElementAccessExpression(read.at) && ast.IsNoSubstitutionTemplateLiteral(sharedmisc.UnwrapExpression(tsx.Unreparse(read.at.AsElementAccessExpression().ArgumentExpression))) {
		return false
	}
	destructured := ast.IsBindingElement(read.at)
	if destructured && hasDefiniteFallback(read.at.Initializer()) {
		return false
	}
	// Metro initializes NODE_ENV on process.env itself; Expo's injected settings use member access.
	if read.name == "NODE_ENV" {
		return false
	}
	if strings.HasPrefix(read.name, expoPublicPrefix) || expoBuiltInName.Test(read.name) {
		return destructured
	}
	return true
}

func expoMessage(name string) string {
	if expoBuiltInName.Test(name) {
		return "Expo inlines its `" + name + "` build setting only when it is read as a member. Read it as `process.env." + name + "`."
	}
	if strings.HasPrefix(name, expoPublicPrefix) {
		return "`" + name + "` is undefined in production builds: Expo inlines `EXPO_PUBLIC_` variables only where the code reads `process.env." + name + "` directly, and destructuring `process.env` finds them only in development. Read it as `process.env." + name + "`."
	}
	return "`process.env." + name + "` is always undefined in the app: Expo inlines only variables starting with `EXPO_PUBLIC_` (and its own EXPO_OS, EXPO_BASE_URL, EXPO_SERVER and EXPO_ROUTER_ built-ins) into the bundle. Keep secrets on a server the app calls, and add the prefix only if the value is safe to publish to every user."
}

func CheckClientEnvUnavailable(context *rule.Context, file string) []*rule.Finding {
	if clientEnvUnavailableConfigFile.Test(file) || coreresource.IsIgnoredSource(context.FS(), context.File, file) {
		return nil
	}
	return append(checkViteReads(context, file), checkExpoReads(context, file)...)
}
