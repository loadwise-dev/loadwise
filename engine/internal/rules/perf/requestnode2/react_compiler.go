package requestnode2

import (
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/frontendlifecycle"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

var compiledPackages = rule.NewKey[map[string]bool](unitID + ".reactCompiler")

var compilerConfigFiles = []string{
	"next.config.js", "next.config.mjs", "next.config.cjs", "next.config.ts", "next.config.mts",
	"babel.config.js", "babel.config.cjs", "babel.config.mjs", "babel.config.json", "babel.config.ts",
	".babelrc", ".babelrc.js", ".babelrc.cjs", ".babelrc.json",
	"vite.config.js", "vite.config.mjs", "vite.config.cjs", "vite.config.ts", "vite.config.mts",
	"app.json",
}

var (
	configComments   = regexp.MustCompile(`(?m)/\*(?s:.*?)\*/|^\s*//[^\n]*`)
	compilerDisabled = regexp.MustCompile(`["']?reactCompiler["']?\s*:\s*false`)
	compilerEnabled  = regexp.MustCompile(`react-compiler|reactCompiler`)
)

// usesReactCompiler is true when the package that owns the file builds with React Compiler, which memoizes the
// value itself. Each package's configuration is read once.
func usesReactCompiler(context *rule.Context) bool {
	fileSystem := context.FS()
	root, found := frontendlifecycle.NearestPackageRoot(fileSystem, tspath.GetDirectoryPath(context.File.FileName()))
	if !found {
		return false
	}
	known := compiledPackages.InProgram(context.Program, func() map[string]bool { return map[string]bool{} })
	if compiled, ok := known[root]; ok {
		return compiled
	}
	// A library that ships compiled code depends on the runtime.
	compiled := frontendlifecycle.ManifestDependencies(fileSystem, root).Has("react-compiler-runtime")
	for _, name := range compilerConfigFiles {
		if compiled {
			break
		}
		if content, ok := fileSystem.ReadFile(tspath.CombinePaths(root, name)); ok {
			content = compilerDisabled.ReplaceAllString(configComments.ReplaceAllString(content, ""), "")
			compiled = compilerEnabled.MatchString(content)
		}
	}
	known[root] = compiled
	return compiled
}
