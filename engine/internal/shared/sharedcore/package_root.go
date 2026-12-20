// Port of lib/shared/package-root.ts.
package sharedcore

import (
	"encoding/json"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

type loadwiseManifest struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Homepage string `json:"homepage"`
	Engines  struct {
		Node string `json:"node"`
	} `json:"engines"`
}

// moduleDirectory stands in for import.meta.dirname, which has no Go counterpart: the package root Node sends with the
// request (decision D17), from which findPackageRoot finds the same folder. Without one (a request that carries no
// package root) the walk would start from a relative path, that is from the process's working directory, so it fails
// instead.
func moduleDirectory(fileSystem vfs.FS) string {
	packageRoot := scanservice.PackageRoot(rule.ScanOf(fileSystem))
	if packageRoot == "" {
		panic("sharedcore.PackageRoot: the request carries no packageRoot")
	}
	return slashes(packageRoot)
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
	return findPackageRoot(fileSystem, moduleDirectory(fileSystem))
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
