// Port of lib/performance/shared-libs.ts.
package perfcore

import (
	"strconv"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

// Bound the number of distinct compiler-settings buckets kept alive in the shared document registry so large monorepos
// with many different tsconfig settings do not accumulate unbounded ASTs.
const maxLiveRegistryKeys = 2

// acquiredDocument is one document a settings bucket holds, counted by how often it was acquired. registryKey is where
// the registry keeps the parsed file.
type acquiredDocument struct {
	filename    string
	registryKey string
	count       int
}

// settingsBucket holds the documents acquired under one set of compiler settings.
type settingsBucket struct {
	settings  *core.CompilerOptions
	docs      *jskit.Map[string, *acquiredDocument]
	filenames *jskit.Set[string]
}

// SharedLibs shares bundled libs and package declarations between the programs of one scan. Snapshots maps a file
// name to its text (IScriptSnapshot in TypeScript).
type SharedLibs struct {
	Snapshots   map[string]string
	liveBuckets *jskit.Map[string, *settingsBucket]
	// registry stands for the TypeScript DocumentRegistry: the parsed file of each (settings bucket, document) key.
	registry map[string]*ast.SourceFile
	// mutex: the TypeScript scan runs on one thread; the programs of a Go scan may not.
	mutex sync.Mutex
}

// settingsKey is `registry.getKeyForCompilationSettings(settings)`. typescript-go keeps everything that changes how a
// file parses in the parse options, so the key only separates the buckets the way the TypeScript's does for the
// options that reach module format and JSX handling.
func settingsKey(settings *core.CompilerOptions) string {
	if settings == nil {
		return ""
	}
	return strconv.Itoa(int(settings.Target)) + "|" + strconv.Itoa(int(settings.Module)) + "|" +
		strconv.Itoa(int(settings.ModuleResolution)) + "|" + strconv.Itoa(int(settings.Jsx)) + "|" +
		strconv.Itoa(int(settings.AllowJs)) + "|" + strconv.Itoa(int(settings.CheckJs))
}

// evictOldestBucketIfNeeded returns the bucket of `activeKey`, most recently used, after dropping the oldest buckets
// beyond the limit. The caller holds the mutex.
func (sharedLibs *SharedLibs) evictOldestBucketIfNeeded(activeKey string, settings *core.CompilerOptions, incomingFile string) *settingsBucket {
	if existing, found := sharedLibs.liveBuckets.Get(activeKey); found {
		sharedLibs.liveBuckets.Delete(activeKey)
		sharedLibs.liveBuckets.Set(activeKey, existing)
		return existing
	}
	for sharedLibs.liveBuckets.Len() >= maxLiveRegistryKeys {
		oldestKey := sharedLibs.liveBuckets.Keys()[0]
		bucket, _ := sharedLibs.liveBuckets.Get(oldestKey)
		sharedLibs.liveBuckets.Delete(oldestKey)
		for _, meta := range bucket.docs.Values() {
			delete(sharedLibs.registry, meta.registryKey)
		}
		remaining := sharedLibs.liveBuckets.Values()
		for _, filename := range bucket.filenames.Values() {
			if filename == incomingFile {
				continue
			}
			heldElsewhere := false
			for _, other := range remaining {
				if other.filenames.Has(filename) {
					heldElsewhere = true
					break
				}
			}
			if !heldElsewhere {
				delete(sharedLibs.Snapshots, filename)
			}
		}
	}
	fresh := &settingsBucket{settings: settings, docs: jskit.NewMap[string, *acquiredDocument](), filenames: jskit.NewSet[string]()}
	sharedLibs.liveBuckets.Set(activeKey, fresh)
	return fresh
}

// Acquire returns the shared source file for `filename`, parsed once per compiler-settings bucket.
func (sharedLibs *SharedLibs) Acquire(
	filename string,
	settings *core.CompilerOptions,
	snapshot string,
	languageOptions ast.SourceFileParseOptions,
) *ast.SourceFile {
	sharedLibs.mutex.Lock()
	defer sharedLibs.mutex.Unlock()
	key := settingsKey(settings)
	bucket := sharedLibs.evictOldestBucketIfNeeded(key, settings, filename)
	scriptKind := core.ScriptKindTS
	// The TypeScript separates documents by script kind and implied node format; typescript-go decides the module
	// format through the parse options.
	documentKey := filename + "\x00" + strconv.Itoa(int(scriptKind)) + "\x00" +
		strconv.FormatBool(languageOptions.ExternalModuleIndicatorOptions.JSX) + strconv.FormatBool(languageOptions.ExternalModuleIndicatorOptions.Force)
	registryKey := key + "\x00" + documentKey
	source := sharedLibs.registry[registryKey]
	if source == nil {
		source = parser.ParseSourceFile(languageOptions, snapshot, scriptKind)
		sharedLibs.registry[registryKey] = source
	}
	if prior, found := bucket.docs.Get(documentKey); found {
		prior.count++
	} else {
		bucket.docs.Set(documentKey, &acquiredDocument{filename: filename, registryKey: registryKey, count: 1})
		bucket.filenames.Add(filename)
	}
	return source
}

// CreateSharedLibs creates the shared document registry; `docMode` is the JSDoc parsing mode (DocMode). typescript-go
// has no such switch, so it only travels here.
func CreateSharedLibs(docMode JSDocParsingMode) *SharedLibs {
	return &SharedLibs{
		Snapshots:   map[string]string{},
		liveBuckets: jskit.NewMap[string, *settingsBucket](),
		registry:    map[string]*ast.SourceFile{},
	}
}
