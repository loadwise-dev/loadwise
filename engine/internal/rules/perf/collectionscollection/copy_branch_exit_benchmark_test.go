package collectionscollection

import "testing"

// Use the existing caller so this file can benchmark either implementation.
// Parsing is excluded. Each iteration checks one candidate assignment.
func BenchmarkCopyTerminalBranch(b *testing.B) {
	for _, sample := range []struct{ name, tail string }{
		{"last-statement", ""},
		{"ordinary-call", "consume(row)"},
		{"direct-break", "break"},
		{"conditional-break", "if (stop) break"},
		{"mixed-continue", "if (stop) break; else continue"},
		{"terminal", "if (stop) { break } else { return result }"},
	} {
		b.Run(sample.name, func(b *testing.B) {
			file := parseCopySource("while (more) { result = result.concat(row); " + sample.tail + " }")
			loop := file.Statements.Nodes[0]
			assignment := loop.Statement().AsBlock().Statements.Nodes[0].Expression()
			b.ReportAllocs()
			for b.Loop() {
				exitsLoopImmediately(assignment, loop)
			}
		})
	}
}
