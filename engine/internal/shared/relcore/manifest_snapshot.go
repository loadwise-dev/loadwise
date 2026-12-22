// Port of lib/reliability/manifest-snapshot.ts.
package relcore

import (
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

const maxManifestBytes = 1 << 20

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
