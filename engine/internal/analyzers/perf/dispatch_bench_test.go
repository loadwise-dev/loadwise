package perf

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/analyzers"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

// Isolate per-file performance dispatch from rule implementation costs.
func BenchmarkPerformanceDispatch(benchmark *testing.B) {
	original := analyzers.IsTestSourceIn
	analyzers.IsTestSourceIn = func(*rule.Context, string) bool { return false }
	benchmark.Cleanup(func() { analyzers.IsTestSourceIn = original })
	const repetitions = 256
	for _, sample := range []struct {
		name   string
		source string
	}{
		{"Requests", "{ const row = await db.users.findOne({id, active: true}); queue.add(row.id, row.name) }\n"},
		{"Literals", "entries.push({id: 10, kind: 'tag', categories: ['api', 'ui'], disabled: false})\n"},
		{"Nested", "items.forEach(item => record(update(item.getKey()), item.value?.map(value => String(value))))\n"},
		{"Blocks", "if (flag) { { { { {} } } } }\n"},
	} {
		benchmark.Run(sample.name, func(benchmark *testing.B) {
			text := "async function render() {\n" + strings.Repeat(sample.source, repetitions) + "}"
			project := testprogram.New(benchmark, map[string]string{"handler.ts": text})
			scan := project.Engine.Scan
			scan.Policy = &rule.Policy{}
			file := project.File(benchmark, "handler.ts")
			benchmark.ReportAllocs()
			benchmark.SetBytes(int64(len(text)))
			for benchmark.Loop() {
				analyzeFile(rule.NewContext(scan, project.Engine, file, "performance"))
			}
		})
	}
}
