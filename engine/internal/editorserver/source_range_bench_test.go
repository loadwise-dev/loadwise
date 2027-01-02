package editorserver

import (
	"fmt"
	"strings"
	"testing"
)

// Each iteration publishes a fresh snapshot so building the line index is included.
func BenchmarkEditorSourceRange(b *testing.B) {
	const kibibyte = 1024
	const bytesPerDiagnostic = 16 * kibibyte
	for _, sample := range []struct {
		name, language, token string
		columnStride          int
	}{
		{"ASCII", "typescript", "name(); ", 8},
		{"Emoji", "typescript", "😀(); ", 6},
		{"CodePoints", "python", "😀(); ", 5},
	} {
		for _, size := range []int{64, 256, 1024} {
			b.Run(fmt.Sprintf("%s/%dKiB", sample.name, size), func(b *testing.B) {
				text := strings.Repeat(sample.token, size*kibibyte/len(sample.token))
				count := len(text) / bytesPerDiagnostic
				stride := bytesPerDiagnostic / len(sample.token) * sample.columnStride
				b.ReportAllocs()
				b.ReportMetric(float64(count), "ranges/op")
				for b.Loop() {
					document := newDocument("sample", text, sample.language, nil, false)
					for i := 1; i <= count; i++ {
						sourceRange(1, 1+i*stride-sample.columnStride, document)
					}
				}
			})
		}
	}
	b.Run("Short", func(b *testing.B) {
		document := newDocument("sample.ts", "const name = '😀';", "", nil, false)
		b.ReportAllocs()
		for b.Loop() {
			sourceRange(1, 7, document)
		}
	})
}
