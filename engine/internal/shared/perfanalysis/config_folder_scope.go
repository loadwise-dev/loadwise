// Port of lib/performance/analysis/config-folder-scope.ts.
// What visiting one project config decides about its folder, shared by the TypeScript and native scans.
package perfanalysis

import (
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/coresyntaxast"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/sharedcore"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

// ConfigFolder is the TS `ConfigFolder` interface (exported because other units build it).
type ConfigFolder struct {
	Config string
	// Scope is nil when the TS field is missing.
	Scope         *string
	Explicit      bool
	ExcludedRoots map[string]bool
}

// JavaScriptBoundary is the third parameter of recordJavaScriptBoundary.
type JavaScriptBoundary struct {
	Companion    bool
	AllowsJs     bool
	ChecksFolder bool
}

// UnpreparedFolderSources lists the sources of an unprepared folder that the scan may check with standalone defaults.
func UnpreparedFolderSources(fileSystem vfs.FS, folder ConfigFolder, isComponentFile func(file string) bool) []string {
	scope := ""
	if folder.Scope != nil {
		scope = *folder.Scope
	}
	sources := []string{}
	for _, source := range sharedcore.UnconfiguredFolderSources(fileSystem, dirname(system.NormalizeSlashes(folder.Config)), isComponentFile) {
		if coresyntaxast.IsInScope(scope, source) && !folder.ExcludedRoots[system.FileKey(source)] {
			sources = append(sources, source)
		}
	}
	return sources
}

// RecordJavaScriptBoundary: the companion jsconfig names the JavaScript the project checks, so its folder needs no
// fallback. The standalone defaults of an unprepared folder already allow JavaScript.
func RecordJavaScriptBoundary(scopesWithoutJs *jskit.Map[string, *LeftOutScope], folder ConfigFolder, boundary JavaScriptBoundary) {
	var jsScope string
	if folder.Scope != nil {
		jsScope = *folder.Scope
	} else {
		jsScope = dirname(system.NormalizeSlashes(folder.Config))
	}
	if boundary.Companion {
		scopesWithoutJs.Delete(jsScope)
		return
	}
	if boundary.AllowsJs || boundary.ChecksFolder {
		return
	}
	leftOut, ok := scopesWithoutJs.Get(jsScope)
	if !ok {
		leftOut = &LeftOutScope{Configs: []string{}, ChecksLeftOut: !folder.Explicit}
	}
	leftOut.Configs = append(leftOut.Configs, folder.Config)
	scopesWithoutJs.Set(jsScope, leftOut)
}
