package queryloopsrequest

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// Exclude parsing and the per-program cache to measure the actual setter check.
func BenchmarkProjectLimitSetters(b *testing.B) {
	ordinary := strings.Repeat("export function read(row) { return row.items.map(item => item.value); }\n", 128)
	assigned := strings.Repeat("result = globalThis.fetch(url); data = axios.get(url); api.interceptors.response.use(handle);\n", 128)
	for _, sample := range []struct{ name, text string }{
		{"ordinary", ordinary},
		{"nearMiss", ordinary + "const settings = defaults; globalThis.fetch === original; axios.get(url);"},
		{"manyCandidates", strings.Repeat("globalThis.fetch(url); axios.get(url); api.interceptors.response.use(handle);\n", 128)},
		{"denseAssignments", assigned},
		{"lateNearMiss", assigned + "global.fetch === nativeFetch; axios.defaultsExtra; api.interceptors.request_2;"},
		{"lateOverrides", assigned + "global /* shim */ .fetch = timedFetch; axios. defaults.timeout = 5000;"},
		{"overrides", ordinary + "globalThis.fetch = timedFetch; axios.defaults.timeout = 5000;"},
	} {
		b.Run(sample.name, func(b *testing.B) {
			context := &rule.Context{Text: sample.text, File: parseClientSource(sample.text)}
			b.ReportAllocs()
			b.SetBytes(int64(len(sample.text)))
			for b.Loop() {
				projectSetsLimit(model.HttpLibraryFetch, context)
				projectSetsLimit(model.HttpLibraryAxios, context)
			}
		})
	}
}
