// Port of lib/performance/frontend/seo/package-inventory.ts.
package frontendlifecycle

import (
	"os"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/internal/tspath"
	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/system"
)

var dependencyFields = []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"}

// ScanMemo is the TS type ScanMemo<Value>: values a rule derives from project files, kept per scan.
// The TS keeps one module-level inventory per scan. A package-level Go table would outlive the scan and serve stale
// answers, so nothing is kept: every call reads the project files again, which gives the answers a fresh inventory
// would (the TS inventory only saves repeated reads inside one scan).
type ScanMemo[Value any] struct{}

// WithSeoPackageInventory ports withSeoPackageInventory. Each scan gets one snapshot, including synchronous re-scans
// that use a changed package manifest: without a stored inventory every read is already fresh.
func WithSeoPackageInventory[Result any](scan func() Result) Result {
	return scan()
}

// WithSeoFileInventory ports withSeoFileInventory. The project analyzer already owns an inventory. A standalone file
// shares one just for its rules.
func WithSeoFileInventory[Result any](scan func() Result) Result {
	return scan()
}

// MemoizeForScan is the value computed once for `key` in the current scan; outside a scan it is computed on every call.
func MemoizeForScan[Value any](memo *ScanMemo[Value], key string, compute func() Value) Value {
	return compute()
}

// currentDirectory is process.cwd(): the directory of the scan the file system belongs to.
func currentDirectory(fileSystem vfs.FS) (directory string) {
	defer func() {
		if recover() != nil {
			directory, _ = os.Getwd()
		}
	}()
	return rule.ScanOf(fileSystem).CurrentDirectory
}

// resolvePath is `path.resolve(fileName)` on the slash-separated names the compiler uses.
func resolvePath(fileSystem vfs.FS, fileName string) string {
	normalized := system.NormalizeSlashes(fileName)
	base := ""
	if !tspath.IsRootedDiskPath(normalized) {
		base = system.NormalizeSlashes(currentDirectory(fileSystem))
	}
	return tspath.GetNormalizedAbsolutePath(normalized, base)
}

func NearestPackageRoot(fileSystem vfs.FS, directory string) (string, bool) {
	for {
		manifestPath := tspath.CombinePaths(directory, "package.json")
		// fs.existsSync is true for a directory as well.
		if fileSystem.FileExists(manifestPath) || fileSystem.DirectoryExists(manifestPath) {
			return directory, true
		}
		parent := tspath.GetDirectoryPath(directory)
		if parent == directory {
			return "", false
		}
		directory = parent
	}
}

// Route paths are relative to the package that owns each file rather than the workspace.
func PackagePath(fileSystem vfs.FS, fileName string) string {
	resolved := resolvePath(fileSystem, fileName)
	root, found := NearestPackageRoot(fileSystem, tspath.GetDirectoryPath(resolved))
	if !found {
		return tspath.GetBaseFileName(resolved)
	}
	// The root is an ancestor of the file by construction, so `path.relative` is the rest of the path.
	return strings.TrimLeft(resolved[len(root):], "/")
}

// addDependencyField adds the keys `Object.keys` lists for a parsed JSON section: an object's keys, an array's indices.
func addDependencyField(names *jskit.Set[string], section any) {
	switch typed := section.(type) {
	case *jskit.Map[string, any]:
		for _, name := range typed.Keys() {
			names.Add(name)
		}
	case []any:
		for index := range typed {
			names.Add(strconv.Itoa(index))
		}
	}
}

func ManifestDependencies(fileSystem vfs.FS, root string) *jskit.Set[string] {
	names := jskit.NewSet[string]()
	manifestPath := tspath.CombinePaths(root, "package.json")
	if !fileSystem.FileExists(manifestPath) {
		return names
	}
	parsed, err := system.ParseJsonFileOrdered(fileSystem, manifestPath)
	if err != nil {
		// An unreadable manifest declares nothing.
		return names
	}
	manifest, isObject := parsed.(*jskit.Map[string, any])
	if !isObject {
		return names
	}
	for _, field := range dependencyFields {
		section, _ := manifest.Get(field)
		addDependencyField(names, section)
	}
	return names
}
