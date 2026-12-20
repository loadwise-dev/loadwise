package injectionrequestforgery

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// The provider files follow test/security/open-redirect-guards.test.ts ("an unresolved configuration getter leaves the
// redirect visible for contextual review" and "an ordinary imported getter is not evidence of a configured site
// origin"); the CommonJS callers are Ghost's `require('../../../shared/url-utils').default`.
var configuredProviderFiles = map[string]string{
	"/repo/url-provider.ts": `import Urls from 'site-urls';
import settings from './settings';
const provider = new Urls({ siteUrl: settings.siteUrl, frozen: true });
export default provider;
`,
	"/repo/settings.ts":        "export default { siteUrl: () => 'https://app.example.com' };\n",
	"/repo/request-context.ts": "export default { siteUrl: () => readCurrentRequest().site };\n",
	"/repo/imported.ts":        "import configuration from './url-provider';\nconfiguration.siteUrl();\n",
	"/repo/required.js":        "const configuration = require('./url-provider').default;\nconfiguration.siteUrl();\n",
	"/repo/required-plain.js":  "const configuration = require('./url-provider');\nconfiguration.siteUrl();\n",
	"/repo/ordinary.js":        "const configuration = require('./request-context').default;\nconfiguration.siteUrl();\n",
}

func TestConfiguredProviderResolvesImportsAndCommonJsRequires(t *testing.T) {
	var roots []string
	for name := range configuredProviderFiles {
		roots = append(roots, name)
	}
	fileSystem := bundled.WrapFS(vfstest.FromMap(configuredProviderFiles, true))
	host := compiler.NewCompilerHost("/repo", fileSystem, bundled.LibPath(), nil, nil)
	options := tsoptions.NewParsedCommandLine(
		&core.CompilerOptions{Lib: []string{"lib.es2022.d.ts"}, AllowJs: core.TSTrue, Module: core.ModuleKindCommonJS},
		roots,
		tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"},
	)
	program := compiler.NewProgram(compiler.ProgramOptions{Config: options, Host: host, SingleThreaded: core.TSTrue})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	for _, example := range []struct {
		file string
		want bool
	}{
		{"/repo/imported.ts", true},
		{"/repo/required.js", true},
		{"/repo/required-plain.js", false},
		{"/repo/ordinary.js", false},
	} {
		statements := tsx.Statements(program.GetSourceFile(example.file).AsNode())
		call := statements[len(statements)-1].Expression()
		callee := call.Expression()
		if !ast.IsCallExpression(call) || !ast.IsPropertyAccessExpression(callee) {
			t.Fatalf("%s: last statement is not a getter call", example.file)
		}
		if got := configuredProvider(callee.Expression(), callee.Name().Text(), typeChecker); got != example.want {
			t.Errorf("%s: configuredProvider = %v, want %v", example.file, got, example.want)
		}
	}
}
