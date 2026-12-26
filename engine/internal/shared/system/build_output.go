// Port of lib/shared/system/build-output.ts.
package system

import (
	pathpkg "path"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// Folder names that hold generated output, vendored dependencies or coverage, but only where a build puts them: at
// the scanned root or beside a project manifest. Elsewhere, such as `src/build/`, the name is the project's own source.

var buildOutputNames = map[string]bool{"build": true, "coverage": true, "dist": true, "target": true, "vendor": true}

var manifests = []string{
	"package.json",
	"Cargo.toml",
	"pom.xml",
	"build.gradle",
	"build.gradle.kts",
	"composer.json",
	"go.mod",
}

// IsBuildOutputFolder: `relative` is the folder's `/`-separated path from `root`; `root` is slash-separated too.
func IsBuildOutputFolder(fileSystem vfs.FS, root string, relative string) bool {
	if !buildOutputNames[pathpkg.Base(relative)] {
		return false
	}
	parent := pathpkg.Dir(relative)
	if parent == "." {
		return true
	}
	for _, manifest := range manifests {
		if pathExists(fileSystem, inventoryPath(root, parent, manifest)) {
			return true
		}
	}
	return false
}

// pathExists is fs.existsSync: true for a file and for a folder.
func pathExists(fileSystem vfs.FS, target string) bool {
	return fileSystem.FileExists(target) || fileSystem.DirectoryExists(target)
}
