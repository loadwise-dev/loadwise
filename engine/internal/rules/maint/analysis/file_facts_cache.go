// Port of lib/maintainability/analysis/file-facts-cache.ts.
// A per-file cache for the part of the source analysis that depends only on one file's text, never on how
// imports resolve (see `FileFacts`). A rescan of a mostly unchanged project re-analyses only the changed
// files' facts. Resolution-dependent results (edges, usages, data access, unused bindings) and every
// cross-file analysis still run in full on each scan, so the findings are the same with the cache on, cold,
// warm or off.
package analysis

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"

	"github.com/microsoft/typescript-go/internal/vfs"
	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
	"github.com/microsoft/typescript-go/loadwise/internal/rule"
	"github.com/microsoft/typescript-go/loadwise/internal/shared/model"
)

// FactsCache is the on-disk store of per-file facts of one project.
type FactsCache interface {
	// Environment is everything outside a single file that its facts depend on; part of every key.
	Environment() string
	// Lookup returns the stored facts of one project-relative file, or nil (undefined in TypeScript).
	Lookup(file string) *model.CachedFileFacts
	// Save stores the facts of the scanned files: the entries of files that were not recomputed are kept.
	Save(scannedFiles []string, fresh *jskit.Map[string, model.CachedFileFacts])
}

// sha256Hex is sha256(...parts): every part is followed by a NUL byte.
func sha256Hex(parts ...string) string {
	hash := sha256.New()
	for _, part := range parts {
		hash.Write([]byte(part))
		hash.Write([]byte{0})
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// analysisLimitsValue is the limits object as JSON.stringify sees it: the keys in the order configuredLimits of
// limits.ts builds them, the optional ones only when set (an undefined value is dropped).
func analysisLimitsValue(limits *model.AnalysisLimits) any {
	if limits == nil {
		return nil
	}
	value := rule.NewObject()
	if limits.AllowedConsoleMethods != nil {
		methods := make([]any, len(limits.AllowedConsoleMethods))
		for index, method := range limits.AllowedConsoleMethods {
			methods[index] = method
		}
		value.Set("allowedConsoleMethods", methods)
	}
	value.Set("largeModuleLines", limits.LargeModuleLines).
		Set("largeClassMembers", limits.LargeClassMembers).
		Set("longParameterCount", limits.LongParameterCount)
	for _, optional := range []struct {
		key   string
		value *int
	}{
		{"maxClassLines", limits.MaxClassLines},
		{"maxDepth", limits.MaxDepth},
		{"maxComplexity", limits.MaxComplexity},
		{"minDuplicateNodes", limits.MinDuplicateNodes},
	} {
		if optional.value != nil {
			value.Set(optional.key, *optional.value)
		}
	}
	return value
}

func declarativeRulesValue(rules []model.DeclarativeImportRule) any {
	if rules == nil {
		return nil
	}
	values := make([]any, len(rules))
	for index, declarative := range rules {
		values[index] = rule.NewObject().
			Set("ruleId", declarative.RuleID).
			Set("module", declarative.Module).
			Set("message", declarative.Message).
			Set("level", declarative.Level)
	}
	return values
}

// FactsKey is the key one file's facts are stored under.
// The key: its text and the options that shape them, under the environment.
func FactsKey(environment string, text string, disk model.DiskFacts, options model.AnalysisOptions) string {
	policy := jskit.JSONStringify([]any{analysisLimitsValue(options.Limits), declarativeRulesValue(options.DeclarativeRules)})
	return sha256Hex(environment, strconv.Itoa(disk.Size), strconv.FormatBool(disk.UTF16), policy, text)
}

// OpenFactsCache returns nil (undefined in TypeScript) when the cache is off (LOADWISE_NO_CACHE=1), when its folder is
// not trusted, or when loadwise has no compiled sources to fingerprint.
//
// TODO(F-scan-program): the store is Node's v8-serialized file under trustedCacheDirectory, read through
// unwatchedFileSystem (both stay in Node), fingerprinted by the compiled sources of the Node tool. The Go engine
// has no way to read or write it, so it always reports the cache as off; the findings are the same with the cache
// off. Node keeps the cache and passes CachedFacts to the Go side if it wants the speed-up.
func OpenFactsCache(fileSystem vfs.FS, root string, inventory []string) FactsCache {
	return nil
}
