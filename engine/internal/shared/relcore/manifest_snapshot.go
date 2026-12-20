// Port of lib/reliability/manifest-snapshot.ts.
package relcore

import (
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const maxManifestBytes = 1 << 20

// WithManifestInventory: each synchronous scan gets its own view, including watch refreshes that reuse a compiler program.
// The inventory only memoizes reads of files that do not change during a scan, so the Go port keeps no scan-wide
// state: every reader has its own view and the scan runs as it is.
// TODO(F-scan-program): a scan-scoped home (rule.Key InScan) would let readers and scan caches share one inventory.
func WithManifestInventory[Result any](scan func() Result) Result {
	return scan()
}

// baseName is path.basename: the last segment, without trailing separators. Node on Windows also splits at a backslash.
func baseName(filename string) string {
	separators := "/"
	if runtime.GOOS == "windows" {
		separators = "/\\"
	}
	trimmed := strings.TrimRight(filename, separators)
	return trimmed[strings.LastIndexAny(trimmed, separators)+1:]
}

// The scanned file is the evidence, so the result depends only on the files being scanned, not on Git state.
func readManifest(fileSystem vfs.FS, filename string) any {
	if baseName(filename) != "package.json" {
		return nil
	}
	metadata := fileSystem.Stat(filename)
	if metadata == nil || !metadata.Mode().IsRegular() || metadata.Size() > maxManifestBytes {
		return nil
	}
	manifest, err := system.ParseJsonFile(fileSystem, filename)
	if err != nil {
		// A missing, unreadable or invalid manifest provides no evidence about the runtime shape.
		return nil
	}
	return manifest
}

// CreateManifestReader reads package.json files through fileSystem; the result is nil where the TS returns undefined.
func CreateManifestReader(fileSystem vfs.FS) func(filename string) any {
	manifests := map[string]any{}
	return func(filename string) any {
		if manifest, known := manifests[filename]; known {
			return manifest
		}
		manifest := readManifest(fileSystem, filename)
		manifests[filename] = manifest
		return manifest
	}
}

// CreateScanCache remembers a value per key for the rest of the current scan.
// Outside a scan each call computes afresh, so the editor never serves a config the user has since changed; the Go port
// keeps no scan-wide state (see WithManifestInventory), so it is always outside a scan.
// TODO(F-scan-program): cache per key once a scan handle is available here.
func CreateScanCache[Value any]() func(key string, compute func() Value) Value {
	return func(key string, compute func() Value) Value {
		return compute()
	}
}
