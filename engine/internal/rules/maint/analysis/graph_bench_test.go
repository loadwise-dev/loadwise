package analysis

import (
	"fmt"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// Most modules only load values. A single retained import of types also requires a second cycle pass.
func BenchmarkCheckGraph(benchmark *testing.B) {
	const moduleCount = 8_000
	input := GraphInput{Files: make([]string, moduleCount)}
	for index := range input.Files {
		input.Files[index] = fmt.Sprintf("src/components/item%04d.ts", index)
	}
	for index, file := range input.Files {
		for _, distance := range []int{1, 5, 20} {
			if index+distance < moduleCount {
				input.Edges = append(input.Edges, model.ModuleEdge{From: file, To: input.Files[index+distance], Line: distance, Column: 1})
			}
		}
	}
	for _, sample := range []struct {
		name      string
		typesOnly bool
	}{
		{"values", false},
		{"values-and-types", true},
	} {
		benchmark.Run(sample.name, func(benchmark *testing.B) {
			input.Edges[0].TypesOnly = sample.typesOnly
			benchmark.ReportAllocs()
			for benchmark.Loop() {
				if len(CheckGraph(input)) != 0 {
					benchmark.Fatal("the graph is acyclic")
				}
			}
		})
	}
}
