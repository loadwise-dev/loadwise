package ormprisma

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/collectionanalysis"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Runs unchanged on the baseline. Keep the compiler and checker warm in both
// cases. A cold batch resets only the program state used by the rules.
func BenchmarkCollectionHelperReturns(b *testing.B) {
	const calls = 100
	for _, helpers := range []int{1, calls} {
		for _, temperature := range []string{"cold", "warm"} {
			b.Run(fmt.Sprintf("%s/helpers=%d", temperature, helpers), func(b *testing.B) {
				var source strings.Builder
				for index := range helpers {
					fmt.Fprintf(&source, `function rows%d(enabled: boolean) {
						const first = { id: 1, label: "first" };
						const second = { id: 2, label: "second" };
						if (!enabled) return [];
						return [first, second];
					}
					`, index)
				}
				for index := range calls {
					fmt.Fprintf(&source, "rows%d(true);\n", index%helpers)
				}
				project := testprogram.New(b, map[string]string{"rows.ts": source.String()})
				file := project.File(b, "rows.ts")
				context := rule.NewContext(project.Engine.Scan, project.Engine, file, "perf")
				sites := tsx.Statements(file.AsNode())[helpers:]
				for _, site := range sites {
					result := helperReturns(site.Expression(), newTrace(context))
					if result == nil || result.Size != collectionanalysis.CollectionSizeBounded || result.Count == nil || *result.Count != 2 {
						b.Fatalf("untraced helper: %+v", result)
					}
				}
				b.ReportAllocs()
				for b.Loop() {
					if temperature == "cold" {
						context.Program = &rule.Program{Scan: context.Scan, TS: project.Program, Checker: context.Checker,
							Options: project.Engine.Options, FS: project.Engine.FS}
					}
					for _, site := range sites {
						helperReturns(site.Expression(), newTrace(context))
					}
				}
			})
		}
	}
}
