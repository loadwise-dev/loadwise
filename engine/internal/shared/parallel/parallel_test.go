package parallel

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/protocol"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func text(value string) *string { return &value }

type sourceSizeFS struct {
	vfs.FS
	scan *rule.Scan
}

func (files sourceSizeFS) LoadwiseScan() *rule.Scan { return files.scan }

func TestSourceBytesResolvesFromScanDirectory(t *testing.T) {
	const input = "/app/file.ts"
	const source = "draft"
	files := sourceSizeFS{
		FS:   vfstest.FromMap(map[string]string{input: source}, true),
		scan: &rule.Scan{CurrentDirectory: "/app"},
	}
	preRead := map[string]*string{filepath.FromSlash(input): text("🌊")}
	if got := sourceBytes(files, "file.ts", preRead); got != 2 {
		t.Errorf("pre-read UTF-16 length = %d", got)
	}
	if got := sourceBytes(files, "file.ts", nil); got != len(source) {
		t.Errorf("disk bytes = %d", got)
	}
}

func TestParseConcurrency(test *testing.T) {
	cases := []struct {
		value string
		want  concurrencySetting
		found bool
	}{
		{"", concurrencySetting{}, false},
		{"off", concurrencySetting{kind: concurrencyOff}, true},
		{"auto", concurrencySetting{kind: concurrencyAuto}, true},
		{"4", concurrencySetting{kind: concurrencyCount, count: 4}, true},
		{"12", concurrencySetting{kind: concurrencyCount, count: 12}, true},
	}
	for _, testCase := range cases {
		got, found := parseConcurrency(text(testCase.value))
		if got != testCase.want || found != testCase.found {
			test.Errorf("parseConcurrency(%q) = %v, %v", testCase.value, got, found)
		}
	}
	if _, found := parseConcurrency(nil); found {
		test.Error("undefined must stay undefined")
	}
	for _, value := range []string{"0", "01", "-1", "2.5", "Auto", " 2", "1e3", "\u0663"} {
		func() {
			defer func() {
				recovered, _ := recover().(error)
				want := "--concurrency must be off, auto or a positive whole number (got " + value + ")."
				if recovered == nil || recovered.Error() != want {
					test.Errorf("parseConcurrency(%q) panicked with %v", value, recovered)
				}
			}()
			parseConcurrency(text(value))
		}()
	}
	if got, _ := parseConcurrency(text("99999999999999999999999")); got.count < 1<<30 {
		test.Errorf("a count beyond int must saturate, got %d", got.count)
	}
}

func TestConfiguredConcurrencyDefaultsToAuto(test *testing.T) {
	if got := configuredConcurrency(map[string]string{}); got.kind != concurrencyAuto {
		test.Errorf("default = %v", got)
	}
	if got := configuredConcurrency(map[string]string{concurrencyVariable: ""}); got.kind != concurrencyAuto {
		test.Errorf("empty = %v", got)
	}
	if got := configuredConcurrency(map[string]string{concurrencyVariable: "3"}); got.count != 3 {
		test.Errorf("3 = %v", got)
	}
}

func TestMachineResourcesHonourTheInheritedBudget(test *testing.T) {
	host := machineResources{cpus: 16, freeMemoryBytes: 32e9}
	cases := []struct {
		budget string
		want   machineResources
	}{
		{"", host},
		{"not json", host},
		{"null", host},
		{"[1]", host},
		{`{"cores":4,"memoryBytes":8e9}`, machineResources{cpus: 4, freeMemoryBytes: 8e9}},
		{`{"cores":64,"memoryBytes":64e9}`, host},
		{`{"cores":0,"memoryBytes":-5}`, host},
		{`{"cores":"4","memoryBytes":1e999}`, host},
		{`{"cores":2.5}`, machineResources{cpus: 2.5, freeMemoryBytes: 32e9}},
		{`{"cores":4} trailing`, host},
		{`{"cores":4}}`, host},
	}
	for _, testCase := range cases {
		got := machineResourcesFor(map[string]string{budgetVariable: testCase.budget}, host)
		if got != testCase.want {
			test.Errorf("budget %q = %v, want %v", testCase.budget, got, testCase.want)
		}
	}
}

func TestChildBudget(test *testing.T) {
	resources := machineResources{cpus: 10, freeMemoryBytes: 10_000_000_001}
	cases := []struct {
		children int
		want     string
	}{
		{0, `{"cores":10,"memoryBytes":10000000001}`},
		{1, `{"cores":10,"memoryBytes":10000000001}`},
		{3, `{"cores":3,"memoryBytes":3333333333}`},
		{40, `{"cores":1,"memoryBytes":250000000}`},
	}
	for _, testCase := range cases {
		if got := childBudget(testCase.children, resources); got != testCase.want {
			test.Errorf("childBudget(%d) = %s, want %s", testCase.children, got, testCase.want)
		}
	}
	if got := childBudgetEnvironment(context.Background()); len(got) != 0 {
		test.Errorf("no budget scope = %v", got)
	}
	got := withChildBudget(context.Background(), 2, resources, childBudgetEnvironment)
	if got[budgetVariable] != `{"cores":5,"memoryBytes":5000000000}` {
		test.Errorf("scoped budget = %v", got)
	}
}

func TestWorkerCount(test *testing.T) {
	resources := machineResources{cpus: 16, freeMemoryBytes: 64 * 1024 * megabyte}
	auto := concurrencySetting{kind: concurrencyAuto}
	cases := []struct {
		name    string
		setting concurrencySetting
		bytes   []int
		want    int
	}{
		{"off", concurrencySetting{kind: concurrencyOff}, []int{9 * megabyte, 9 * megabyte}, 0},
		{"a single program", auto, []int{50 * megabyte}, 0},
		{"a number below two", concurrencySetting{kind: concurrencyCount, count: 1}, []int{megabyte, megabyte}, 0},
		{"a number above the programs", concurrencySetting{kind: concurrencyCount, count: 8}, []int{1, 1, 1}, 3},
		{"small programs", auto, []int{40 * megabyte, megabyte, megabyte / 2}, 0},
		{"half the cores", auto, repeated(20, 5*megabyte), 8},
		{"never more than programs", auto, []int{5 * megabyte, 5 * megabyte, 5 * megabyte}, 3},
	}
	for _, testCase := range cases {
		if got := workerCount(testCase.setting, testCase.bytes, resources); got != testCase.want {
			test.Errorf("%s: workerCount = %d, want %d", testCase.name, got, testCase.want)
		}
	}
	// Memory bound: 3 GB free holds 0.6 * 3 GB / (384 MB + 150 * 20 MB = 3.4 GB) < 1 worker.
	tight := machineResources{cpus: 16, freeMemoryBytes: 3 * 1024 * megabyte}
	if got := workerCount(auto, []int{20 * megabyte, 20 * megabyte, 20 * megabyte}, tight); got != 0 {
		test.Errorf("tight memory = %d", got)
	}
	// 20 GB free: floor(0.6 * 20480 / 3384) = 3 workers.
	roomy := machineResources{cpus: 16, freeMemoryBytes: 20 * 1024 * megabyte}
	if got := workerCount(auto, repeated(6, 20*megabyte), roomy); got != 3 {
		test.Errorf("roomy memory = %d", got)
	}
}

func repeated(count int, value int) []int {
	values := make([]int, count)
	for index := range values {
		values[index] = value
	}
	return values
}

func TestWorkerExecArgv(test *testing.T) {
	cases := []struct {
		argv []string
		want []string
	}{
		{nil, nil},
		{[]string{"--max-old-space-size=4096"}, nil},
		{[]string{"--input-type=module", "--trace-warnings"}, []string{"--trace-warnings"}},
		{[]string{"--eval", "code()", "--foo"}, []string{"--foo"}},
		{[]string{"-p", "1", "-pe=2", "x"}, []string{"x"}},
	}
	for _, testCase := range cases {
		if got := workerExecArgv(testCase.argv); !reflect.DeepEqual(got, testCase.want) {
			test.Errorf("workerExecArgv(%v) = %v, want %v", testCase.argv, got, testCase.want)
		}
	}
}

func TestRefusedOptions(test *testing.T) {
	message := "Initiated Worker with invalid execArgv flags: --max-old-space-size, --stack-size"
	if got := refusedOptions("ERR_WORKER_INVALID_EXEC_ARGV", message); !reflect.DeepEqual(got, []string{"--max-old-space-size", "--stack-size"}) {
		test.Errorf("refused = %v", got)
	}
	if got := refusedOptions("OTHER", message); got != nil {
		test.Errorf("other code = %v", got)
	}
	if got := refusedOptions("ERR_WORKER_INVALID_EXEC_ARGV", "invalid execArgv flags: "); got != nil {
		test.Errorf("empty list = %v", got)
	}
	// `.` stops at a line break, so the capture is the last line's.
	if got := refusedOptions("ERR_WORKER_INVALID_EXEC_ARGV", "invalid execArgv flags: -a\nmore"); got != nil {
		test.Errorf("line break = %v", got)
	}
	// The leftmost prefix whose rest has no line break wins, even when the prefix appears again inside the capture.
	if got := refusedOptions("ERR_WORKER_INVALID_EXEC_ARGV", "invalid execArgv flags: -a, invalid execArgv flags: -b"); !reflect.DeepEqual(got, []string{"-a", "invalid execArgv flags: -b"}) {
		test.Errorf("repeated prefix = %v", got)
	}
	if got := refusedOptions("ERR_WORKER_INVALID_EXEC_ARGV", "invalid execArgv flags: -a\ninvalid execArgv flags: -b"); !reflect.DeepEqual(got, []string{"-b"}) {
		test.Errorf("second line = %v", got)
	}
	if got := withoutRefusedOptions([]string{"--a", "--b", "--c"}, []string{"--b"}); !reflect.DeepEqual(got, []string{"--a", "--c"}) {
		test.Errorf("without = %v", got)
	}
}

func TestPlansDetachAndAttach(test *testing.T) {
	plain := rule.NewFinding("a.ts", 1, 1, "rule", "message")
	planned := rule.NewFinding("a.ts", 2, 1, "rule", "message")
	planned.SetPlan("errorCause", "cause")
	planned.SetPlan("throwString", "throw")
	detached := detachPlans([]*rule.Finding{plain, planned})
	if len(detached) != 1 || detached[0].Finding != 1 {
		test.Fatalf("detached = %+v", detached)
	}
	copies := []*rule.Finding{rule.NewFinding("a.ts", 1, 1, "rule", "message"), rule.NewFinding("a.ts", 2, 1, "rule", "message")}
	attachPlans(copies, detached)
	if copies[0].Plans != nil {
		test.Error("a finding without plans gained some")
	}
	if got := copies[1].Plans.Keys(); !reflect.DeepEqual(got, []string{"errorCause", "throwString"}) {
		test.Errorf("attached keys = %v", got)
	}
	attachPlans(copies, []protocol.Plan{{Finding: 1, Plans: rule.NewObject().Set("errorCause", "later")}})
	if value, _ := copies[1].Plans.Get("errorCause"); value != "later" {
		test.Errorf("a re-attached plan = %v", value)
	}
}

func TestIsAnalyzerSkipList(test *testing.T) {
	for _, key := range []string{"performance", "standaloneReliability", "accessibility"} {
		if !isAnalyzerSkipList(key) {
			test.Errorf("%s is a skip list", key)
		}
	}
	if isAnalyzerSkipList("toString") {
		test.Error("toString is not a skip list")
	}
}
