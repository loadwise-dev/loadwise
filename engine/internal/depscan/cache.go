package depscan

// The 24 h answer cache, in the file and format the Node CLI wrote: {"queries": {"name@version": {"at", "ids"}},
// "vulnerabilities": {"<id>": {"at", "vulnerability"}}}.

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system/fixwrite"
)

const (
	cacheFileName       = "osv-ecosystem-v2.json"
	legacyCacheFileName = "osv-npm-v1.json"
	maxCacheBytes       = 32 << 20
	cacheDirectoryMode  = 0o700
	cacheFileMode       = 0o600
)

// DefaultCacheDirectory is the loadwise folder of the operating system's cache directory.
func DefaultCacheDirectory(getenv func(string) string) string {
	home, _ := os.UserHomeDir()
	either := func(configured string, fallback ...string) string {
		if value := getenv(configured); value != "" {
			return value
		}
		return filepath.Join(append([]string{home}, fallback...)...)
	}
	var base string
	switch runtime.GOOS {
	case "windows":
		base = either("LOCALAPPDATA", "AppData", "Local")
	case "darwin":
		base = filepath.Join(home, "Library", "Caches")
	default:
		base = either("XDG_CACHE_HOME", ".cache")
	}
	return filepath.Join(base, "loadwise")
}

func cacheName(origin string) string {
	if origin == osvOrigin {
		return cacheFileName
	}
	sum := sha256.Sum256([]byte(origin))
	return "osv-ecosystem-v2-" + hex.EncodeToString(sum[:]) + ".json"
}

type osvCache struct{ queries, vulnerabilities *jsv.Object }

func emptyCache() *osvCache { return &osvCache{jsv.NewObject(), jsv.NewObject()} }

// boundedText is readBoundedFixText: the text of a regular file of valid UTF-8 up to maximum bytes.
func boundedText(file string, maximum int64) (string, bool) {
	handle, err := observed.OpenNonBlocking(file)
	if err != nil {
		return "", false
	}
	defer handle.Close()
	info, err := handle.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > maximum {
		return "", false
	}
	content, err := io.ReadAll(io.LimitReader(handle, info.Size()+1))
	if err != nil || int64(len(content)) > info.Size() || !utf8.Valid(content) {
		return "", false
	}
	return string(content), true
}

// readCache keeps the entries that are still fresh and have the shape the report reads. A missing, corrupt or
// unreadable cache only costs speed.
func readCache(file string, now, lifetime float64) *osvCache {
	cache := emptyCache()
	if file == "" {
		return cache
	}
	contents, ok := boundedText(file, maxCacheBytes)
	if !ok || contents == "" {
		return cache
	}
	parsed, err := jsv.Parse(contents)
	document, _ := parsed.(*jsv.Object)
	if err != nil || document == nil {
		return cache
	}
	fresh := func(name string, into *jsv.Object, valid func(entry *jsv.Object, key string) bool) {
		for _, member := range document.Object(name).Members() {
			entry, _ := member.Value.(*jsv.Object)
			if entry == nil {
				continue
			}
			at, timed := entry.Number("at")
			if timed && at <= now && now-at < lifetime && valid(entry, member.Key) {
				into.Set(member.Key, entry)
			}
		}
	}
	if document.Object("queries") != nil {
		fresh("queries", cache.queries, func(entry *jsv.Object, _ string) bool { return isStringList(entry.Get("ids")) })
	}
	if document.Object("vulnerabilities") != nil {
		fresh("vulnerabilities", cache.vulnerabilities, func(entry *jsv.Object, id string) bool {
			return validCachedRecord(entry.Object("vulnerability"), id)
		})
	}
	return cache
}

func isStringList(value jsv.Value) bool {
	items, ok := value.([]any)
	return ok && !slices.ContainsFunc(items, func(item any) bool {
		text, isText := item.(string)
		return !isText || text == ""
	})
}

func validCachedRecord(record *jsv.Object, id string) bool {
	if record == nil {
		return false
	}
	ownID, hasID := record.String("id")
	_, hasSummary := record.String("summary")
	_, hasWithdrawn := record.Get("withdrawn").(bool)
	aliases, _ := record.Array("aliases")
	_, hasSeverity := record.Array("severity")
	_, hasAffected := record.Array("affected")
	return hasID && ownID != "" && hasSummary && hasWithdrawn && isStringList(record.Get("aliases")) &&
		(ownID == id || slices.Contains(aliases, any(id))) && hasSeverity && hasAffected
}

// writeCache publishes the cache with private permissions. A cache that cannot be written only costs speed.
func writeCache(file string, cache *osvCache) {
	if err := os.MkdirAll(filepath.Dir(file), cacheDirectoryMode); err != nil {
		return
	}
	document := jsv.NewObject(jsv.Member{Key: "queries", Value: cache.queries},
		jsv.Member{Key: "vulnerabilities", Value: cache.vulnerabilities})
	mode := cacheFileMode
	_ = fixwrite.WriteFileAtomic(file, jsv.MustStringify(document, 0), &mode)
}
