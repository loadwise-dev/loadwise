// Port of lib/performance/parallel/concurrency.ts.
package parallel

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/microsoft/typescript-go/loadwise/internal/jskit"
)

// concurrencySetting is how many worker threads scan a checker's programs: `off` scans them one after another on the
// main thread. The TypeScript type is 'off' | 'auto' | number.
type concurrencySetting struct {
	// kind is concurrencyOff, concurrencyAuto or concurrencyCount.
	kind string
	// count is the number of workers when kind is concurrencyCount.
	count int
}

const (
	concurrencyOff   = "off"
	concurrencyAuto  = "auto"
	concurrencyCount = "count"
)

const concurrencyVariable = "LOADWISE_CONCURRENCY"

// The cores and memory a parent such as `check` leaves to one checker, as JSON `{ "cores": n, "memoryBytes": n }`.
const budgetVariable = "LOADWISE_CONCURRENCY_BUDGET"

const megabyte = 1024 * 1024

// A worker loads TypeScript, the analyzers and the bundled lib files before its first program.
const workerBaseBytes = 384 * megabyte

// Measured on n8n's batches (about 20 MB of root source each, 3 GB of heap each): roots pull in their imports and
// declarations, so a program takes about this many heap bytes per byte of root source text.
const heapBytesPerSourceByte = 150

// Leave room for the main thread, the operating system and the other checkers `check` runs beside this one.
const freeMemoryShare = 0.6

// Starting a thread costs about a second of loading; two programs this small finish sooner on the main thread.
const minimumParallelSourceBytes = 2 * megabyte

// parseConcurrency returns the setting and true, or false for `undefined` (no value or an empty one). A value that is
// not off, auto or a positive whole number panics with the TypeScript's error text.
func parseConcurrency(value *string) (concurrencySetting, bool) {
	if value == nil || *value == "" {
		return concurrencySetting{}, false
	}
	if *value == concurrencyOff || *value == concurrencyAuto {
		return concurrencySetting{kind: *value}, true
	}
	if isPositiveWholeNumber(*value) {
		return concurrencySetting{kind: concurrencyCount, count: wholeNumberCount(*value)}, true
	}
	panic(fmt.Errorf("--concurrency must be off, auto or a positive whole number (got %s).", *value))
}

// isPositiveWholeNumber is /^[1-9]\d*$/ (`\d` is ASCII digits only in JavaScript).
func isPositiveWholeNumber(value string) bool {
	if value == "" || value[0] < '1' || value[0] > '9' {
		return false
	}
	for index := 1; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}

// wholeNumberCount is Number(value), saturating where a double would exceed an int; callers only take the minimum
// with a program count.
func wholeNumberCount(value string) int {
	count, err := strconv.Atoi(value)
	if err != nil {
		return math.MaxInt
	}
	return count
}

// processEnvironment is `process.env`.
func processEnvironment() map[string]string {
	environment := map[string]string{}
	for _, entry := range os.Environ() {
		name, value, found := strings.Cut(entry, "=")
		if found && name != "" {
			environment[name] = value
		}
	}
	return environment
}

// configuredConcurrency is the setting `--concurrency` or LOADWISE_CONCURRENCY chose; programs run in parallel unless
// it says `off`.
func configuredConcurrency(environment map[string]string) concurrencySetting {
	var value *string
	if text, found := environment[concurrencyVariable]; found {
		value = &text
	}
	if setting, found := parseConcurrency(value); found {
		return setting
	}
	return concurrencySetting{kind: concurrencyAuto}
}

// machineResources is the cores and free memory a checker may use. The TypeScript type has two number fields.
type machineResources struct {
	cpus            float64
	freeMemoryBytes float64
}

// partialResources is `Partial<MachineResources>`: nil is undefined.
type partialResources struct {
	cpus            *float64
	freeMemoryBytes *float64
}

// positiveNumber is the value when it is a finite number above zero, nil otherwise.
func positiveNumber(value any) *float64 {
	number, isNumber := value.(json.Number)
	if !isNumber {
		return nil
	}
	// A literal beyond the double range parses to infinity, which Number.isFinite rejects.
	parsed, _ := strconv.ParseFloat(number.String(), 64)
	if math.IsInf(parsed, 0) || math.IsNaN(parsed) || parsed <= 0 {
		return nil
	}
	return &parsed
}

func inheritedBudget(environment map[string]string) partialResources {
	text := environment[budgetVariable]
	if text == "" {
		return partialResources{}
	}
	// A malformed budget leaves this checker the machine's own measure. json.Valid, unlike a stream decoder's More,
	// also rejects trailing text such as a stray closing brace, as JSON.parse does.
	if !json.Valid([]byte(text)) {
		return partialResources{}
	}
	decoder := json.NewDecoder(strings.NewReader(text))
	decoder.UseNumber()
	var budget any
	if err := decoder.Decode(&budget); err != nil {
		return partialResources{}
	}
	fields, isObject := budget.(map[string]any)
	if !isObject {
		return partialResources{}
	}
	return partialResources{
		cpus:            positiveNumber(fields["cores"]),
		freeMemoryBytes: positiveNumber(fields["memoryBytes"]),
	}
}

// machineResourcesFor is `machineResources(environment)`: this checker's cores and memory, the machine's, within any
// share its parent process gave it. `host` is what `os.availableParallelism()` and the smaller of `os.freemem()` and
// `process.availableMemory()` report; Go's standard library has no free-memory probe, so the caller supplies it.
func machineResourcesFor(environment map[string]string, host machineResources) machineResources {
	budget := inheritedBudget(environment)
	cpus := host.cpus
	if budget.cpus != nil {
		cpus = math.Min(cpus, *budget.cpus)
	}
	freeMemoryBytes := host.freeMemoryBytes
	if budget.freeMemoryBytes != nil {
		freeMemoryBytes = math.Min(freeMemoryBytes, *budget.freeMemoryBytes)
	}
	return machineResources{cpus: cpus, freeMemoryBytes: freeMemoryBytes}
}

// childBudget is one child's share when `children` checkers that build programs run side by side.
func childBudget(children int, resources machineResources) string {
	share := float64(max(1, children))
	cores := math.Max(1, math.Floor(resources.cpus/share))
	memoryBytes := math.Floor(resources.freeMemoryBytes / share)
	return `{"cores":` + jskit.NumberToString(cores) + `,"memoryBytes":` + jskit.NumberToString(memoryBytes) + `}`
}

type childBudgetKey struct{}

// withChildBudget runs `start` so every checker it spawns gets an equal share of this process's cores and memory.
// The TypeScript scopes the budget with an AsyncLocalStorage; Go carries it in the context handed to `start`.
func withChildBudget[Result any](
	parent context.Context,
	children int,
	resources machineResources,
	start func(budgeted context.Context) Result,
) Result {
	return start(context.WithValue(parent, childBudgetKey{}, childBudget(children, resources)))
}

// childBudgetEnvironment is the environment a spawned checker needs to stay within its share.
func childBudgetEnvironment(budgeted context.Context) map[string]string {
	budget, found := budgeted.Value(childBudgetKey{}).(string)
	if !found {
		return map[string]string{}
	}
	return map[string]string{budgetVariable: budget}
}

func estimatedWorkerBytes(largestSourceBytes int) float64 {
	return float64(workerBaseBytes) + float64(largestSourceBytes)*heapBytesPerSourceByte
}

// workerCount is the worker count for programs whose root sources weigh `sourceBytes`, or 0 to keep the serial scan.
// `auto` follows ESLint's `--concurrency auto`: half the cores, never more workers than programs, and here also no
// more than free memory holds when every worker builds a program as large as the largest one.
func workerCount(setting concurrencySetting, sourceBytes []int, resources machineResources) int {
	if setting.kind == concurrencyOff || len(sourceBytes) < 2 {
		return 0
	}
	if setting.kind == concurrencyCount {
		if setting.count < 2 {
			return 0
		}
		return min(setting.count, len(sourceBytes))
	}
	bySize := append([]int(nil), sourceBytes...)
	sort.SliceStable(bySize, func(left int, right int) bool { return bySize[left] > bySize[right] })
	// The largest program bounds the wall time; parallel work only pays when the others are worth a thread.
	parallelBytes := 0
	for _, programBytes := range bySize[1:] {
		parallelBytes += programBytes
	}
	if parallelBytes < minimumParallelSourceBytes {
		return 0
	}
	byCores := math.Max(1, math.Floor(resources.cpus/2))
	byMemory := math.Floor(resources.freeMemoryBytes * freeMemoryShare / estimatedWorkerBytes(bySize[0]))
	count := math.Min(math.Min(byCores, byMemory), float64(len(sourceBytes)))
	if count < 2 {
		return 0
	}
	return int(count)
}
