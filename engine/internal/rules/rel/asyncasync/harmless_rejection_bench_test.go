package asyncasync

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Measure a fresh search per discarded call. The same inner call sites are
// revisited through distinct calls to shared(), never across searches.
func BenchmarkHarmlessRejectionSearch(b *testing.B) {
	const fanout = 12
	for _, sample := range []struct {
		name, body string
		rejects    bool
	}{
		{"Leaf", "return 1", false},
		{"RejectingLeaf", "await Promise.reject(new Error())", true},
		{"SingleChild", "await quiet()", false},
		{"SharedChildren", strings.Repeat("await shared();", fanout), false},
	} {
		b.Run(sample.name, func(b *testing.B) {
			source := "async function quiet() {}\n" +
				"async function shared() {" + strings.Repeat("await quiet();", fanout) + "}\n" +
				"async function run() {" + sample.body + "}\nrun();"
			project := testprogram.New(b, map[string]string{"work.ts": source})
			file := project.File(b, "work.ts")
			context := rule.NewContext(project.Engine.Scan, project.Engine, file, "rel")
			statements := tsx.Statements(file.AsNode())
			call := statements[len(statements)-1].Expression()
			helper := calleeImplementation(call, context)
			if helper == nil || implementationMayReject(call, helper, context, newRejectionSearch()) != sample.rejects {
				b.Fatal("unexpected initial rejection result")
			}
			b.ReportAllocs()
			for b.Loop() {
				if implementationMayReject(call, helper, context, newRejectionSearch()) != sample.rejects {
					b.Fatal("rejection result changed")
				}
			}
		})
	}
}
