// Port of lib/shared/package-root.ts.
package sharedcore

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/microsoft/typescript-go/internal/vfs"
)

type loadwiseManifest struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Homepage string `json:"homepage"`
	Engines  struct {
		Node string `json:"node"`
	} `json:"engines"`
}

// TODO(F-scan-program): import.meta.dirname has no Go counterpart. The folder of the running binary stands in for it
// (it sits below the package root in a checkout and in node_modules/loadwise); Node could pass the package root in
// the request instead.
func moduleDirectory() string {
	executable, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return slashes(filepath.Dir(executable))
}

// The build emits into dist/, but the manifest, polyglot rules, schema and vendored compiler stay at
// the package root, so they are found from the nearest folder above this module that has a
// package.json, both in a checkout and in node_modules/loadwise.
func findPackageRoot(fileSystem vfs.FS, directory string) string {
	for folder := directory; ; folder = nodeDirname(folder) {
		if safeExists(fileSystem, nodeJoin(folder, "package.json")) {
			return folder
		}
		if folder == nodeDirname(folder) {
			throwError("No package.json above " + directory)
		}
	}
}

// PackageRoot is packageRoot, which TypeScript computes when the module loads.
func PackageRoot(fileSystem vfs.FS) string {
	return findPackageRoot(fileSystem, moduleDirectory())
}

// PackagePath is packagePath.
func PackagePath(fileSystem vfs.FS, segments ...string) string {
	return nodeJoin(append([]string{PackageRoot(fileSystem)}, segments...)...)
}

// The built CLI entry point, which every command that runs loadwise in a child process starts.
func cliEntryPath(fileSystem vfs.FS) string {
	return PackagePath(fileSystem, "dist/bin/loadwise.js")
}

// PackageManifest is packageManifest.
func PackageManifest(fileSystem vfs.FS) loadwiseManifest {
	text, found := fileSystem.ReadFile(PackagePath(fileSystem, "package.json"))
	if !found {
		throwError("Cannot read " + PackagePath(fileSystem, "package.json"))
	}
	var manifest loadwiseManifest
	if err := json.Unmarshal([]byte(text), &manifest); err != nil {
		panic(err)
	}
	return manifest
}
