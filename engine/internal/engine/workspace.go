package engine

import (
	"encoding/json"
	"path"
	"strings"
	"sync"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// An import of a sibling workspace package that standard resolution cannot find falls back to the package's source
// entry.

var sourceExtensions = []string{".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs"}

var (
	builtFolder      = regexp.MustCompile(`^(?:dist|build|lib|out)/`)
	leadingDotSlash  = regexp.MustCompile(`^\./`)
	sourceExtension  = regexp.MustCompile(`(?:\.d)?\.[cm]?[jt]sx?$`)
	relativeOrRooted = regexp.MustCompile(`^[./]`)
)

// emittedSources are the source extensions TypeScript tries, in its order, for the extension of an emitted file.
var emittedSources = map[string][]string{
	".js":  {".ts", ".tsx", ".js", ".jsx"},
	".jsx": {".tsx", ".ts", ".jsx", ".js"},
	".mjs": {".mts", ".mjs"},
	".cjs": {".cts", ".cjs"},
}

type workspaceEntryKey struct{ directory, subpath string }

// workspaceEntries memoises entry lookups for one job. The memo is not shared between jobs: a job that took an answer
// from another job's lookup would not record the probes its outcome depends on.
type workspaceEntries struct {
	fs      vfs.FS
	entries sync.Map // workspaceEntryKey -> string
}

func (w *workspaceEntries) find(directory string, subpath string) string {
	key := workspaceEntryKey{directory, subpath}
	if known, ok := w.entries.Load(key); ok {
		return known.(string)
	}
	entry := w.sourceEntry(directory, subpath)
	w.entries.Store(key, entry)
	return entry
}

func (w *workspaceEntries) sourceEntry(directory string, subpath string) string {
	stems := []string{path.Join("src", subpath), subpath}
	if subpath == "" {
		stems = stems[:0]
		for _, declared := range w.declaredEntries(directory) {
			stem := sourceExtension.ReplaceAllString(leadingDotSlash.ReplaceAllString(declared, ""), "")
			stems = append(stems, builtFolder.ReplaceAllString(stem, "src/"), stem)
		}
		stems = append(stems, "src/index", "index")
	}
	if entry := w.firstSource(directory, stems, sourceSuffixes); entry != "" {
		return entry
	}
	// An ES module import names the emitted file, so `List.js` stands for the source `List.tsx`.
	extension := path.Ext(subpath)
	stem := strings.TrimSuffix(subpath, extension)
	return w.firstSource(directory, []string{path.Join("src", stem), stem}, emittedSources[extension])
}

func (w *workspaceEntries) firstSource(directory string, stems []string, suffixes []string) string {
	root := path.Clean(directory)
	for _, stem := range stems {
		if strings.ContainsRune(stem, 0) {
			continue
		}
		for _, suffix := range suffixes {
			candidate := path.Join(root, stem+suffix)
			if !strings.HasPrefix(candidate, root+"/") {
				continue
			}
			if w.fs.FileExists(candidate) {
				return candidate
			}
		}
	}
	return ""
}

var sourceSuffixes = func() []string {
	suffixes := append([]string{}, sourceExtensions...)
	for _, extension := range sourceExtensions {
		suffixes = append(suffixes, "/index"+extension)
	}
	return suffixes
}()

func (w *workspaceEntries) declaredEntries(directory string) []string {
	text, ok := w.fs.ReadFile(path.Join(directory, "package.json"))
	if !ok {
		return nil
	}
	var manifest map[string]any
	if json.Unmarshal([]byte(text), &manifest) != nil {
		return nil
	}
	var declared []string
	for _, field := range []string{"types", "typings", "main"} {
		if value, ok := manifest[field].(string); ok {
			declared = append(declared, value)
		}
	}
	return declared
}

// packageNameOf mirrors lib/shared/system/text-helpers.ts.
func packageNameOf(specifier string) string {
	parts := strings.SplitN(specifier, "/", 3)
	if strings.HasPrefix(parts[0], "@") && len(parts) > 1 {
		return parts[0] + "/" + parts[1]
	}
	return parts[0]
}

func isRelativeOrAbsoluteSpecifier(specifier string) bool {
	if relativeOrRooted.MatchString(specifier) {
		return true
	}
	return len(specifier) > 2 && specifier[1] == ':' && (specifier[2] == '/' || specifier[2] == '\\')
}
