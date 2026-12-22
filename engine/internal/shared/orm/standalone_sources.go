// Port of lib/reliability/standalone-sources.ts.
// The swallowed-error rule only reads syntax, so it can also check the project's source files that no
// TypeScript program analyzed (plain JavaScript without `allowJs`, scripts outside `include`)
// without building a second program. The scan runs this once, after every program has run.

package orm

import (
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

var implementationFile = jsre.MustCompile(`(?<!\.d)\.[cm]?[jt]sx?$`, "i")

func standaloneKey(fileSystem vfs.FS, file string) string {
	key := system.FileKey(tspath.ResolvePath(system.CurrentDirectory(fileSystem), file))
	if fileSystem.UseCaseSensitiveFileNames() {
		return key
	}
	return jskit.ToLowerCase(key)
}

// pathExists is fs.existsSync(file): a file or a folder.
func pathExists(fileSystem vfs.FS, file string) bool {
	return fileSystem.FileExists(file) || fileSystem.DirectoryExists(file)
}

// Scripts and bundles can sit in folders with no tsconfig of their own, so the repository is the
// unit, not the config folder.
func repositoryRoot(fileSystem vfs.FS, configFolder string) string {
	for folder := configFolder; ; folder = tspath.GetDirectoryPath(folder) {
		if pathExists(fileSystem, tspath.CombinePaths(folder, ".git")) {
			return folder
		}
		if tspath.GetDirectoryPath(folder) == folder {
			return configFolder
		}
	}
}

// The shallowest folders that hold the given files.
func holdingFolders(fileSystem vfs.FS, files []string) []string {
	unique := jskit.NewSet[string]()
	for _, file := range files {
		unique.Add(tspath.GetDirectoryPath(tspath.ResolvePath(system.CurrentDirectory(fileSystem), file)))
	}
	folders := unique.Values()
	jskit.SortStable(folders, func(left string, right string) int {
		return tsx.UTF16Len(left) - tsx.UTF16Len(right)
	})
	// Check path ancestors instead of comparing every pair of sibling directories.
	kept := map[string]bool{}
	holding := []string{}
	for _, folder := range folders {
		// GetDirectoryPath answers with `/`, so a key with Windows separators would never match its parent's.
		key := tspath.NormalizeSlashes(standaloneKey(fileSystem, folder))
		current := key
		isHolding := false
		for !kept[current] {
			parent := tspath.GetDirectoryPath(current)
			if parent == current {
				kept[key] = true
				isHolding = true
				break
			}
			current = parent
		}
		if isHolding {
			holding = append(holding, folder)
		}
	}
	return holding
}

// VisitedConfig is the TypeScript interface of the same name, exported because callers build it for SweptFolders.
type VisitedConfig struct {
	Config string
	// Scope is empty when undefined.
	Scope string
	// Explicit is a config file named on the command line.
	Explicit  bool
	FileNames []string
}

// SweptFolders returns the folders to sweep for one visited config. A folder input sweeps that folder. A config named
// on the command line lists exactly what it checks, so only the folders holding its sources are swept. An unfiltered
// monorepo sweeps the repository, including scripts between the packages.
func SweptFolders(fileSystem vfs.FS, visited VisitedConfig) []string {
	if visited.Explicit {
		candidates := []string{}
		for _, file := range visited.FileNames {
			if implementationFile.Test(file) && (visited.Scope == "" || system.IsPathInsideOrEqual(visited.Scope, file)) {
				candidates = append(candidates, file)
			}
		}
		return holdingFolders(fileSystem, candidates)
	}
	if visited.Scope != "" {
		return []string{visited.Scope}
	}
	return []string{repositoryRoot(fileSystem, tspath.GetDirectoryPath(tspath.ResolvePath(system.CurrentDirectory(fileSystem), visited.Config)))}
}

// CountsWithStandalone returns the scannedFiles and standaloneCoverage of Pick<ScanResult, ...>; the coverage is nil
// when the TypeScript omits the key.
func CountsWithStandalone(scannedFiles int, standaloneCoverage *model.StandaloneCoverage) (int, *model.StandaloneCoverage) {
	coverage := model.StandaloneCoverage{}
	if standaloneCoverage != nil {
		coverage = *standaloneCoverage
	}
	if coverage.Checked != 0 || coverage.Skipped != 0 || coverage.Excluded != 0 {
		return scannedFiles + coverage.Checked, standaloneCoverage
	}
	return scannedFiles + coverage.Checked, nil
}
