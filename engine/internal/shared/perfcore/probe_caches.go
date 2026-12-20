// Port of lib/performance/probe-caches.ts.
package perfcore

import (
	"path/filepath"
	"runtime"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

// maximumCachedCharacters: up to this many characters of file text stay cached, so a very large monorepo cannot
// exhaust the heap through it.
const maximumCachedCharacters = 64 * 1024 * 1024

// useCaseSensitiveFileNames is `ts.sys.useCaseSensitiveFileNames`: Windows and macOS file systems ignore case.
func useCaseSensitiveFileNames() bool {
	return runtime.GOOS != "windows" && runtime.GOOS != "darwin"
}

// CanonicalFileName is the compiler host's `getCanonicalFileName` (lower-cased on case-insensitive file systems).
func CanonicalFileName(fileName string) string {
	return tspath.GetCanonicalFileName(fileName, useCaseSensitiveFileNames())
}

// CachePathTest limits file system probe reuse to a single one-shot run. Watch uses TypeScript's live host. The
// programs of one scan may probe from several goroutines, which the JavaScript never does, so the results are locked.
func CachePathTest(test func(filename string) bool) func(filename string) bool {
	var mutex sync.Mutex
	results := map[string]bool{}
	return func(filename string) bool {
		mutex.Lock()
		exists, known := results[filename]
		mutex.Unlock()
		if !known {
			exists = test(filename)
			mutex.Lock()
			results[filename] = exists
			mutex.Unlock()
		}
		return exists
	}
}

// cachedText is one entry of CacheFileText: ok is false for a cached `undefined`.
type cachedText struct {
	text string
	ok   bool
}

// CacheFileText: every config of a monorepo loads the shared packages again, so a one-shot run reads each file
// once. Files beyond the budget are read again on demand, which only costs time. `read` and the returned function
// report `ok` false for the TypeScript `undefined`; `preRead` is nil when undefined and maps a canonical name to its
// text (nil pointer for an unreadable file).
func CacheFileText(read func(filename string) (string, bool), preRead map[string]*string) func(filename string) (string, bool) {
	var mutex sync.Mutex
	texts := map[string]cachedText{}
	cachedCharacters := 0
	return func(filename string) (string, bool) {
		mutex.Lock()
		defer mutex.Unlock()
		if cached, known := texts[filename]; known {
			return cached.text, cached.ok
		}
		if preRead != nil {
			// path.resolve starts from the process's working directory, as filepath.Abs does.
			resolved, err := filepath.Abs(filename)
			if err != nil {
				resolved = filepath.Clean(filename)
			}
			if preReadText, hasPreRead := preRead[CanonicalFileName(resolved)]; hasPreRead {
				entry := cachedText{ok: preReadText != nil}
				if preReadText != nil {
					entry.text = *preReadText
				}
				texts[filename] = entry
				return entry.text, entry.ok
			}
		}
		text, ok := read(filename)
		if ok && cachedCharacters+jskit.Length(text) > maximumCachedCharacters {
			return text, ok
		}
		texts[filename] = cachedText{text: text, ok: ok}
		if ok {
			cachedCharacters += jskit.Length(text)
		}
		return text, ok
	}
}
