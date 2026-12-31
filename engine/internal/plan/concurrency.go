package plan

import (
	"math"
	"runtime"
	"slices"
	"strconv"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// concurrency is a ConcurrencySetting: off, auto, or a worker count.
type concurrency struct {
	off     bool
	workers int // 0 is auto
}

var concurrencyCount = regexp.MustCompile(`^[1-9]\d*$`)

// concurrencySetting is configuredConcurrency after bin/loadwise.ts moved --concurrency into LOADWISE_CONCURRENCY,
// which every child inherits.
func concurrencySetting(argv []string, getenv func(string) string) (concurrency, error) {
	value, given := "", false
	end := slices.Index(argv, "--")
	for index := 0; index < len(argv); index++ {
		option := argv[index]
		if end >= 0 && index >= end {
			break
		}
		switch {
		case option == "--concurrency":
			value, given = "missing", true
			if index+1 < len(argv) {
				index++
				value = argv[index]
			}
		case strings.HasPrefix(option, "--concurrency="):
			value, given = option[len("--concurrency="):], true
		}
	}
	if !given {
		value = getenv("LOADWISE_CONCURRENCY")
	}
	switch {
	case value == "" || value == "auto":
		return concurrency{}, nil
	case value == "off":
		return concurrency{off: true}, nil
	case concurrencyCount.MatchString(value):
		workers, err := strconv.Atoi(value)
		if err != nil {
			workers = math.MaxInt
		}
		return concurrency{workers: workers}, nil
	}
	return concurrency{}, &Error{Message: "--concurrency must be off, auto or a positive whole number (got " + value + ").", ExitCode: invalidInputCode}
}

// Resources are a checker's MachineResources: its cores and free memory.
type Resources struct {
	CPUs            int
	FreeMemoryBytes float64
}

func (options Options) machineResources() Resources {
	if options.Resources != nil {
		return *options.Resources
	}
	return Resources{CPUs: runtime.GOMAXPROCS(0), FreeMemoryBytes: float64(freeMemoryBytes())}
}

// share is the budget withChildBudget gives each of children checkers, within which the child measures the machine
// again; the measure is the same.
func (resources Resources) share(children int) Resources {
	children = max(1, children)
	return Resources{
		CPUs:            max(1, resources.CPUs/children),
		FreeMemoryBytes: math.Floor(resources.FreeMemoryBytes / float64(children)),
	}
}

const (
	megabyte                 = 1024 * 1024
	goJobBaseBytes           = 64 * megabyte
	goHeapBytesPerSourceByte = 8
	freeMemoryShare          = 0.6
	minimumPartFiles         = 256
	maximumParts             = 4
)

const (
	engineProtocolVersion     = 4
	defaultBatchSourceBytes   = 24 * megabyte
	defaultMaintWorkerLimit   = 8
	parallelMaintFromJSFiles  = 600
	batchSourceBytesVariable  = "LOADWISE_BATCH_SOURCE_BYTES"
	maintWorkersVariable      = "LOADWISE_MAINT_WORKERS"
	onlyEngineUnitsVariable   = "LOADWISE_ENGINE_UNITS"
	onlyEngineRulesVariable   = "LOADWISE_ENGINE_RULES"
	defaultAstroDocumentValue = "null"
)

const (
	performancePillar   = "performance"
	reliabilityPillar   = "reliability"
	securityPillar      = "security"
	accessibilityPillar = "accessibility"
)

// goWorkerCount is goWorkerCount of concurrency.ts.
func goWorkerCount(setting concurrency, memorySourceBytes []int, resources Resources) int {
	if setting.off {
		return 1
	}
	sizes := slices.Clone(memorySourceBytes)
	slices.SortStableFunc(sizes, func(left, right int) int { return right - left })
	total := 0
	for _, size := range sizes {
		total += size
	}
	alongsideLargest := len(sizes)
	if len(sizes) > 0 && sizes[0] != 0 {
		alongsideLargest = int(math.Ceil(float64(total) / float64(sizes[0])))
	}
	coreLimit := min(resources.CPUs, alongsideLargest)
	if setting.workers > 0 {
		coreLimit = setting.workers
	}
	remaining := resources.FreeMemoryBytes * freeMemoryShare
	count := 0
	for _, bytes := range sizes {
		remaining -= float64(goJobBaseBytes + bytes*goHeapBytesPerSourceByte)
		if remaining < 0 || count >= coreLimit {
			break
		}
		count++
	}
	return max(1, count)
}

// planGoPrograms is planGoPrograms of go-programs.ts: the jobs Go runs, with large programs of a config split into
// parts that report a slice of the inputs each, and the worker count.
func planGoPrograms(jobs []*programJob, setting concurrency, pillars []string, resources Resources) ([]*programJob, int) {
	budgetByConfig := map[string]int{}
	for _, job := range jobs {
		if job.config != "" {
			budgetByConfig[job.config] = max(budgetByConfig[job.config], job.sourceBytes)
		}
	}
	cost := func(job *programJob) int {
		if budget := budgetByConfig[job.config]; job.config != "" && budget != 0 {
			return budget
		}
		return job.sourceBytes
	}
	costs := func(jobs []*programJob) []int {
		values := make([]int, len(jobs))
		for index, job := range jobs {
			values[index] = cost(job)
		}
		return values
	}
	eligible := slices.Contains(pillars, performancePillar) && allProgramPlanningPillars(pillars)
	slots := 1
	if eligible {
		sizes := costs(jobs)
		if len(jobs) == 1 {
			sizes = []int{cost(jobs[0]), cost(jobs[0]), cost(jobs[0]), cost(jobs[0])}
		}
		slots = goWorkerCount(setting, sizes, resources)
	}
	total := 0
	for _, job := range jobs {
		total += len(job.inputs)
	}
	target := max(minimumPartFiles, int(math.Ceil(float64(total)/float64(slots))))
	planned := []*programJob{}
	split := false
	nextIndex := 0
	for _, job := range jobs {
		nextIndex = max(nextIndex, job.index+1)
	}
	for _, job := range jobs {
		count := min(maximumParts, len(job.inputs)/minimumPartFiles, int(math.Round(float64(len(job.inputs))/float64(target))))
		if count < 2 || job.config == "" || len(job.virtualScripts) > 0 || hasDuplicateInputs(job.inputs) {
			planned = append(planned, job)
			continue
		}
		for part := range count {
			start := part * len(job.inputs) / count
			end := (part + 1) * len(job.inputs) / count
			piece := *job
			piece.index = nextIndex
			nextIndex++
			piece.inputs = job.inputs[start:end]
			piece.recordsEmails = part == 0 && job.recordsEmails
			piece.recordsSchemaToolingFiles = part == 0 && job.recordsSchemaToolingFiles
			planned = append(planned, &piece)
		}
		split = true
	}
	workers := goWorkerCount(setting, costs(planned), resources)
	if workers == 1 && split {
		return jobs, goWorkerCount(setting, costs(jobs), resources)
	}
	return planned, workers
}

func hasDuplicateInputs(inputs []string) bool {
	seen := make(map[string]bool, len(inputs))
	for _, file := range inputs {
		key := canonicalFileName(resolveNative(file))
		if seen[key] {
			return true
		}
		seen[key] = true
	}
	return false
}

// allProgramPlanningPillars is supportsGoProgramPlanning of every pillar.
func allProgramPlanningPillars(pillars []string) bool {
	for _, pillar := range pillars {
		if pillar != performancePillar && pillar != reliabilityPillar && pillar != accessibilityPillar {
			return false
		}
	}
	return true
}
