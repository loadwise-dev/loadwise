package analysis

import (
	"slices"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

// cycleAdvice names the simplest way to end a cycle.
func cycleAdvice(names []string, cycle []*graphEdge) string {
	for _, edge := range cycle {
		if edge.typesOnly {
			return "`" + names[edge.from] + "` uses no value from `" + names[edge.to] +
				"`, but `verbatimModuleSyntax` keeps the import in the output. Use only `import type` or `export type` for that file, which ends this cycle."
		}
	}
	return "Move the code both sides need into a new module that imports neither, or pass the value in as a parameter instead of importing it. A lazy `require()` only hides the cycle."
}

// allCycleDiagnostics reports the cycles of imports that bring in a value first. A cycle that only closes through an
// import of types is reported for files that are in no other cycle.
func allCycleDiagnostics(names []string, adjacency [][]*graphEdge, isBarrel func(string) bool) []model.LocatedFinding {
	isTypesOnly := func(edge *graphEdge) bool { return edge.typesOnly }
	if !slices.ContainsFunc(adjacency, func(edges []*graphEdge) bool { return slices.ContainsFunc(edges, isTypesOnly) }) {
		findings, _ := cycleDiagnostics(names, adjacency, adjacency, nil, isBarrel)
		return findings
	}
	values, needed := make([][]*graphEdge, len(adjacency)), make([][]*graphEdge, len(adjacency))
	for from, edges := range adjacency {
		values[from] = slices.DeleteFunc(slices.Clone(edges), isTypesOnly)
		needed[from] = withoutRepeatedTypes(edges, values[from])
	}
	findings, cyclic := cycleDiagnostics(names, values, adjacency, nil, isBarrel)
	typeCycles, _ := cycleDiagnostics(names, needed, adjacency, cyclic, isBarrel)
	return append(findings, typeCycles...)
}

// withoutRepeatedTypes leaves out an import of types from a file that another import takes a value from, because writing
// it as `import type` does not end a cycle.
func withoutRepeatedTypes(edges, values []*graphEdge) []*graphEdge {
	if len(values) == len(edges) {
		return edges
	}
	loaded := map[int]bool{}
	for _, edge := range values {
		loaded[edge.to] = true
	}
	return slices.DeleteFunc(slices.Clone(edges), func(edge *graphEdge) bool { return edge.typesOnly && loaded[edge.to] })
}

func importersOf(adjacency [][]*graphEdge) [][]int {
	importers := make([][]int, len(adjacency))
	for from, edges := range adjacency {
		for _, edge := range edges {
			importers[edge.to] = append(importers[edge.to], from)
		}
	}
	return importers
}
