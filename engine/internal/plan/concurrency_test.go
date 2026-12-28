package plan

import (
	"fmt"
	"slices"
	"testing"
)

func TestConcurrencySetting(t *testing.T) {
	for value, want := range map[string]concurrency{"": {}, "auto": {}, "off": {off: true}, "4": {workers: 4}} {
		got, err := concurrencySetting(nil, func(string) string { return value })
		if err != nil || got != want {
			t.Errorf("%q: %+v, %v", value, got, err)
		}
	}
	for _, value := range []string{"0", "-1", "1.5", "many", "missing"} {
		if _, err := concurrencySetting([]string{"--concurrency", value}, func(string) string { return "" }); err == nil {
			t.Errorf("%q was accepted", value)
		}
	}
}

func repeated(count, size int) []int {
	return slices.Repeat([]int{size}, count)
}

func TestWorkerCountFollowsCoresProgramsAndMemory(t *testing.T) {
	ample := Resources{CPUs: 10, FreeMemoryBytes: 16 << 30}
	tight := Resources{CPUs: 10, FreeMemoryBytes: 1000 * megabyte}
	lopsided := append([]int{25 * megabyte, 6 * megabyte, 6 * megabyte, 6 * megabyte, 6 * megabyte}, repeated(12, megabyte)...)
	for _, testCase := range []struct {
		name      string
		setting   concurrency
		sizes     []int
		resources Resources
		want      int
	}{
		{"auto uses every core", concurrency{}, repeated(12, megabyte), ample, 10},
		{"never more than programs", concurrency{}, repeated(3, megabyte), ample, 3},
		{"an explicit count is kept", concurrency{workers: 3}, repeated(12, megabyte), ample, 3},
		{"up to one per program", concurrency{workers: 16}, repeated(12, megabyte), ample, 12},
		{"off", concurrency{off: true}, repeated(12, megabyte), ample, 1},
		{"auto stops where the largest sets the pace", concurrency{}, lopsided, ample, 3},
		{"an explicit count goes past that", concurrency{workers: 8}, lopsided, ample, 8},
		{"auto stays within memory", concurrency{}, repeated(4, 25*megabyte), tight, 2},
		{"so does an explicit count", concurrency{workers: 8}, repeated(4, 25*megabyte), tight, 2},
		{"one program that does not fit still runs", concurrency{}, []int{200 * megabyte}, tight, 1},
	} {
		if got := goWorkerCount(testCase.setting, testCase.sizes, testCase.resources); got != testCase.want {
			t.Errorf("%s: %d, want %d", testCase.name, got, testCase.want)
		}
	}
}

func TestCheckersShareTheMachineEqually(t *testing.T) {
	machine := Resources{CPUs: 16, FreeMemoryBytes: 32 << 30}
	for children, want := range map[int]Resources{0: machine, 2: {CPUs: 8, FreeMemoryBytes: 16 << 30}} {
		if got := machine.share(children); got != want {
			t.Errorf("%d children: %+v", children, got)
		}
	}
}

func largeJob() *programJob {
	inputs := make([]string, 1024)
	for index := range inputs {
		inputs[index] = fmt.Sprintf("/project/input-%d.ts", index)
	}
	return &programJob{
		index: 7, config: "/project/tsconfig.json", inputs: inputs, roots: append(slices.Clone(inputs), "/project/env.d.ts"),
		sourceBytes: 4 * megabyte, recordsEmails: true, recordsSchemaToolingFiles: true,
	}
}

func TestALargeProgramIsSplitPerWorker(t *testing.T) {
	ample := Resources{CPUs: 10, FreeMemoryBytes: 16 << 30}
	source := largeJob()
	pillars := []string{performancePillar, reliabilityPillar, accessibilityPillar}
	parts, workers := planGoPrograms([]*programJob{source}, concurrency{workers: 4}, pillars, ample)
	if workers != 4 || len(parts) != 4 {
		t.Fatalf("%d parts for %d workers", len(parts), workers)
	}
	inputs := []string{}
	for position, part := range parts {
		inputs = append(inputs, part.inputs...)
		if !slices.Equal(part.roots, source.roots) || part.sourceBytes != source.sourceBytes ||
			part.recordsEmails != (position == 0) || part.recordsSchemaToolingFiles != (position == 0) {
			t.Errorf("part %d: %+v", position, part)
		}
	}
	if !slices.Equal(inputs, source.inputs) {
		t.Error("the parts do not hold the inputs in order")
	}
	// Two programs of this size fit in the free memory.
	if parts, _ := planGoPrograms([]*programJob{source}, concurrency{workers: 4}, pillars, Resources{CPUs: 10, FreeMemoryBytes: 400 * megabyte}); len(parts) != 2 {
		t.Errorf("low memory: %d parts", len(parts))
	}
}

func TestProgramsThatKeepOneChecker(t *testing.T) {
	ample := Resources{CPUs: 10, FreeMemoryBytes: 16 << 30}
	perf := []string{performancePillar}
	for name, change := range map[string]func(job *programJob){
		"standalone":      func(job *programJob) { job.config = "" },
		"duplicate input": func(job *programJob) { job.inputs = append(job.inputs, job.inputs[0]) },
		"virtual script":  func(job *programJob) { job.virtualScripts = [][2]string{{"view.ts", "const value = 1"}} },
	} {
		job := largeJob()
		change(job)
		if parts, _ := planGoPrograms([]*programJob{job}, concurrency{workers: 4}, perf, ample); len(parts) != 1 {
			t.Errorf("%s: %d parts", name, len(parts))
		}
	}
	for name, testCase := range map[string]struct {
		setting concurrency
		pillars []string
	}{
		"serial":              {concurrency{workers: 1}, perf},
		"concurrency off":     {concurrency{off: true}, perf},
		"accessibility alone": {concurrency{workers: 4}, []string{accessibilityPillar}},
		"security":            {concurrency{workers: 4}, []string{performancePillar, securityPillar}},
	} {
		if parts, _ := planGoPrograms([]*programJob{largeJob()}, testCase.setting, testCase.pillars, ample); len(parts) != 1 {
			t.Errorf("%s: %d parts", name, len(parts))
		}
	}
}

// Schema tooling is recorded by the programs before the first one with project references, and only they enable it.
func TestSchemaToolingIsPlannedInProgramOrder(t *testing.T) {
	run := &sourceRun{tracksSchemaTooling: true}
	for step, testCase := range []struct{ references, records, enables bool }{
		{true, false, false},
		{false, true, true},
		{true, true, false},
	} {
		if records, enables := run.planSchemaTooling(testCase.references); records != testCase.records || enables != testCase.enables {
			t.Errorf("step %d: records %v, enables %v", step, records, enables)
		}
	}
	if records, enables := (&sourceRun{}).planSchemaTooling(false); records || enables {
		t.Error("an untracked scan records schema tooling")
	}
}
