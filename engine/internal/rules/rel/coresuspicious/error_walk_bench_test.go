package coresuspicious_test

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coreboundary"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/rel/coresuspicious"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
)

func BenchmarkErrorWalks(b *testing.B) {
	const file = "service.ts"
	const operations = 500
	body := strings.Repeat("total += Math.max(0, next());\n", operations)
	for _, sample := range []struct {
		name, tail string
		want       int
	}{
		{"no-handlers", "", 0},
		{"rejection", "Promise.reject(1).then(undefined, () => {});", 1},
		{"catch", "try { next(); } catch {}", 1},
		{"escaped", `const separator = "\n";`, 0},
	} {
		b.Run(sample.name, func(b *testing.B) {
			source := "export function sum(next: () => number) { let total = 0;\n" + body + sample.tail + "\nreturn total; }"
			project := testprogram.New(b, map[string]string{file: source})
			parsed := project.File(b, file)
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				context := rule.NewContext(project.Engine.Scan, project.Engine, parsed, "rel")
				count := len(coresuspicious.CheckSwallowedErrors(context, file, nil))
				count += len(coreboundary.CheckErrorValues(context, file, true, false))
				if count != sample.want {
					b.Fatalf("got %d findings, want %d", count, sample.want)
				}
			}
		})
	}
}
