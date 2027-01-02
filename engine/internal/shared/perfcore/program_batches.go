package perfcore

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// A config whose root files hold more source than this cannot be analysed as one program inside a 6 GB heap (n8n: 162
// MB of source), so its roots are split into several programs.
const defaultBatchSourceBytes = 24 * 1024 * 1024

// Internal tuning knob, like LOADWISE_TAINT_CALL_HOPS; tests lower it to force batching. The TypeScript keeps a
// fractional value; the Go limit is whole bytes, so a fraction is cut off.
func batchSourceBytes() int {
	configured, valid := jskit.ToNumber(os.Getenv("LOADWISE_BATCH_SOURCE_BYTES"))
	if valid && configured > 0 && configured < float64(int(^uint(0)>>1)) {
		return int(configured)
	}
	return defaultBatchSourceBytes
}

// batchPlanInput is the `BatchPlanInput` interface.
type batchPlanInput struct {
	inputs []string
	sizeOf func(file string) int
	// packageOf is the nearest package.json directory of a file, so a package's files stay together.
	packageOf func(file string) string
	limit     int
	// retainedBytes: bytes of non-batch roots retained in every batch program (declarations, out-of-scope, fact files).
	retainedBytes int
}

type projectFactPattern struct {
	pattern *jsre.Regexp
	mayHave func(text string) bool
}

var projectFactPatterns = []projectFactPattern{
	{
		pattern: jsre.MustCompile(`['"](?:express-rate-limit|rate-limiter-flexible|express-slow-down|@fastify\/rate-limit|fastify-rate-limit|hono-rate-limiter|@nestjs\/throttler)['"]`, ""),
		mayHave: func(text string) bool {
			return containsFactToken(text, "rate", "-limit") ||
				containsFactToken(text, "express", "-slow-down") ||
				strings.Contains(text, "@nestjs/throttler")
		},
	},
	{
		pattern: jsre.MustCompile(`['"](?:helmet|@fastify\/helmet|fastify-helmet|koa-helmet|lusca)(?:\/[^'"]*)?['"]`, ""),
		mayHave: func(text string) bool {
			return strings.Contains(text, "helmet") || strings.Contains(text, "lusca")
		},
	},
	{
		pattern: jsre.MustCompile(`x-content-type-options|strict-transport-security`, "i"),
		mayHave: func(text string) bool {
			return containsFoldASCII(text, "x-content-type-options") ||
				containsFoldASCII(text, "strict-transport-security")
		},
	},
	{
		pattern: jsre.MustCompile(`['"]express-async-(?:errors|handler)['"]`, ""),
		mayHave: func(text string) bool {
			return containsFactToken(text, "express", "-async-")
		},
	},
	{
		pattern: jsre.MustCompile(`\bValidationPipe\b`, ""),
		mayHave: func(text string) bool {
			return strings.Contains(text, "ValidationPipe")
		},
	},
	{
		pattern: jsre.MustCompile(`\b_id\s*:\s*(?:\{[^{}]*\btype\s*:\s*)?(?:(?:mongoose\.)?(?:Schema\.Types\.)?String\b|['"]String['"])`, ""),
		mayHave: func(text string) bool {
			return strings.Contains(text, "_id") && strings.Contains(text, "String")
		},
	},
	{
		pattern: jsre.MustCompile(`\b(?:toJSON|toObject)\s*:|\.set\(\s*['"](?:toJSON|toObject)['"]|\bmethods\.(?:toJSON|toObject)\b`, ""),
		mayHave: func(text string) bool {
			return containsFactToken(text, "to", "JSON") || containsFactToken(text, "to", "Object")
		},
	},
	{
		pattern: jsre.MustCompile(`\b(?:bootstrapApplication|provideZonelessChangeDetection|provideExperimentalZonelessChangeDetection|provideZoneChangeDetection)\b`, ""),
		mayHave: func(text string) bool {
			if containsFactToken(text, "bootstrap", "Application") {
				return true
			}
			// All three remaining tokens require the same rare uppercase byte.
			if strings.IndexByte(text, 'Z') < 0 {
				return false
			}
			return containsFactToken(text, "provide", "ZonelessChangeDetection") ||
				containsFactToken(text, "provideExperimental", "ZonelessChangeDetection") ||
				containsFactToken(text, "provide", "ZoneChangeDetection")
		},
	},
}

// containsFactToken is strings.Contains(text, prefix+suffix). Search for
// the rare initial byte of the suffix first. Starting at a common letter
// like 't' in "toJSON" makes Index check many more positions in source.
func containsFactToken(text, prefix, suffix string) bool {
	for len(text) >= len(prefix)+len(suffix) {
		start := strings.Index(text[len(prefix):], suffix)
		if start < 0 {
			return false
		}
		if strings.HasPrefix(text[start:], prefix) {
			return true
		}
		text = text[start+1:]
	}
	return false
}

// containsFoldASCII reports whether text contains lower (lowercase ASCII with a hyphen) ignoring ASCII case. A hyphen
// has no other case, so strings.IndexByte can skip from one candidate to the next instead of comparing every byte.
// A window of len(lower) bytes holds as many runes as lower only when it is ASCII, so EqualFold folds ASCII alone.
func containsFoldASCII(text, lower string) bool {
	anchor := strings.IndexByte(lower, '-')
	for from := anchor; from < len(text); {
		found := strings.IndexByte(text[from:], '-')
		if found < 0 {
			return false
		}
		start := from + found - anchor
		if end := start + len(lower); end <= len(text) && strings.EqualFold(text[start:end], lower) {
			return true
		}
		from += found + 1
	}
	return false
}

// IsProjectFactFile reports whether the input supplies facts needed by other batches.
func IsProjectFactFile(file string, readFile func(filename string) (string, bool)) bool {
	text, ok := readFile(file)
	if !ok {
		return false
	}
	for _, entry := range projectFactPatterns {
		if entry.mayHave(text) && entry.pattern.Test(text) {
			return true
		}
	}
	return false
}

// planBatches splits `inputs` into consecutive batches so each batch plus `retainedBytes` fits within `limit`. Files
// are grouped by package directory (sorted), so cross-file facts inside a package mostly stay inside one batch; a
// package larger than the budget is cut along its sorted file order. A single input is never split from itself, and
// input under the budget stays one batch.
func planBatches(input batchPlanInput) [][]string {
	inputs, sizeOf, packageOf, limit, retainedBytes := input.inputs, input.sizeOf, input.packageOf, input.limit, input.retainedBytes
	sizes := make(map[string]int, len(inputs))
	for _, file := range inputs {
		sizes[file] = sizeOf(file)
	}
	total := 0
	for _, size := range sizes {
		total += size
	}
	if total+retainedBytes <= limit {
		return [][]string{append([]string{}, inputs...)}
	}
	batchLimit := max(1, limit/4, limit-retainedBytes)

	byPackage := jskit.NewMap[string, []string]()
	for _, file := range inputs {
		directory := packageOf(file)
		group, _ := byPackage.Get(directory)
		byPackage.Set(directory, append(group, file))
	}
	batches := [][]string{}
	current := []string{}
	currentBytes := 0
	flush := func() {
		if len(current) > 0 {
			batches = append(batches, current)
		}
		current = []string{}
		currentBytes = 0
	}
	add := func(file string) {
		size := sizes[file]
		if len(current) > 0 && currentBytes+size > batchLimit {
			flush()
		}
		current = append(current, file)
		currentBytes += size
	}
	directories := byPackage.Keys()
	jskit.SortStable(directories, jskit.CompareStrings)
	for _, directory := range directories {
		group, _ := byPackage.Get(directory)
		groupBytes := 0
		for _, file := range group {
			groupBytes += sizes[file]
		}
		// A package that fits whole starts a fresh batch rather than straddling two.
		if groupBytes <= batchLimit && currentBytes+groupBytes > batchLimit {
			flush()
		}
		jskit.SortStable(group, jskit.CompareStrings)
		for _, file := range group {
			add(file)
		}
	}
	flush()
	return batches
}

// PackageDirectoryFinder resolves each file's nearest package directory, remembering directories already seen. The
// paths are the platform's own, as Node's `path` module gives them.
func PackageDirectoryFinder(fileExists func(filename string) bool) func(file string) string {
	known := map[string]string{}
	var find func(directory string) string
	find = func(directory string) string {
		if cached, seen := known[directory]; seen {
			return cached
		}
		parent := filepath.Dir(directory)
		found := directory
		if !fileExists(filepath.Join(directory, "package.json")) && parent != directory {
			found = find(parent)
		}
		known[directory] = found
		return found
	}
	return func(file string) string {
		resolved, err := filepath.Abs(file)
		if err != nil {
			resolved = filepath.Clean(file)
		}
		return find(filepath.Dir(resolved))
	}
}

// BatchRoots are the roots of one batch's program: every root that is not an analysed input (declarations, files
// outside scope), any project-wide fact files, plus this batch's inputs. `retainedFacts` is nil when undefined.
func BatchRoots(roots []string, allInputs *jskit.Set[string], batch *jskit.Set[string], retainedFacts *jskit.Set[string]) []string {
	selected := []string{}
	for _, file := range roots {
		if !allInputs.Has(file) || batch.Has(file) || retainedFacts != nil && retainedFacts.Has(file) {
			selected = append(selected, file)
		}
	}
	return selected
}

// ConfigBatchPlanInput is the object parameter of `planConfigBatches`.
type ConfigBatchPlanInput struct {
	Roots      []string
	Inputs     []string
	AllInputs  *jskit.Set[string]
	ConfigName string
	PackageOf  func(file string) string
	ReadFile   func(filename string) (string, bool)
	// SizeOf is nil when undefined: the size of the file on disk, 0 when unknown.
	SizeOf func(file string) int
	// IsFactFile, when set, replaces IsProjectFactFile(file, ReadFile) with a precomputed lookup.
	IsFactFile func(file string) bool
	// Limit is 0 when undefined: LOADWISE_BATCH_SOURCE_BYTES, else 24 MiB.
	Limit int
}

// ConfigBatchPlan is what `planConfigBatches` returns.
type ConfigBatchPlan struct {
	Batches       [][]string
	RetainedFacts *jskit.Set[string]
	Notes         []string
}

// PlanConfigBatches splits a config's inputs into batches that fit the memory budget. `fileSystem` serves the
// default `SizeOf`.
func PlanConfigBatches(fileSystem vfs.FS, input ConfigBatchPlanInput) ConfigBatchPlan {
	sizeOf := input.SizeOf
	if sizeOf == nil {
		// sourceBytes of the TypeScript: ts.sys.getFileSize, 0 when unknown.
		sizeOf = func(file string) int {
			info := fileSystem.Stat(file)
			if info == nil {
				return 0
			}
			return int(info.Size())
		}
	}
	limit := input.Limit
	if limit == 0 {
		limit = batchSourceBytes()
	}
	retainedFacts := jskit.NewSet[string]()
	inputBytes := 0
	nonInputBytes := 0
	for _, file := range input.Roots {
		bytes := sizeOf(file)
		if input.AllInputs.Has(file) {
			inputBytes += bytes
		} else {
			nonInputBytes += bytes
		}
	}
	if inputBytes+nonInputBytes > limit {
		for _, file := range input.Inputs {
			if isRetainedFactFile(file, input) {
				retainedFacts.Add(file)
			}
		}
	}
	retainedBytes := nonInputBytes
	for _, file := range retainedFacts.Values() {
		retainedBytes += sizeOf(file)
	}
	batches := planBatches(batchPlanInput{
		inputs:        input.Inputs,
		sizeOf:        sizeOf,
		packageOf:     input.PackageOf,
		limit:         limit,
		retainedBytes: retainedBytes,
	})
	batchLimit := max(1, limit/4, limit-retainedBytes)
	notes := []string{}
	if len(batches) > 1 {
		notes = append(notes, "Note: "+input.ConfigName+": analysed in "+strconv.Itoa(len(batches))+" batches to fit memory; cross-file findings between batches may be missing.")
		if retainedBytes+batchLimit > limit {
			retainedMegabytes := jskit.ToFixed(float64(retainedBytes)/(1024*1024), 1)
			limitMegabytes := jskit.ToFixed(float64(limit)/(1024*1024), 1)
			notes = append(notes, "Note: "+input.ConfigName+": retained declarations and project-wide roots ("+retainedMegabytes+" MB) exceed the "+limitMegabytes+" MB batch budget; memory use may exceed the target.")
		}
	}
	return ConfigBatchPlan{Batches: batches, RetainedFacts: retainedFacts, Notes: notes}
}

func isRetainedFactFile(file string, input ConfigBatchPlanInput) bool {
	if input.IsFactFile != nil {
		return input.IsFactFile(file)
	}
	return IsProjectFactFile(file, input.ReadFile)
}
