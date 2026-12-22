// Port of lib/performance/analysis/config-folder-scope.ts.
// What visiting one project config decides about its folder, shared by the TypeScript and native scans.
package perfanalysis

import (
	"github.com/loadwise-dev/loadwise/engine/internal/shared/coresyntaxast"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedcore"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// ConfigFolder is the TS `ConfigFolder` interface (exported because other units build it).
type ConfigFolder struct {
	Config string
	// Scope is nil when the TS field is missing.
	Scope         *string
	Explicit      bool
	ExcludedRoots map[string]bool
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
