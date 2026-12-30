package rootunused

import (
	"fmt"
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func signatureUsageInput(exports []model.ExportedName) UnusedModulesInput {
	const file = "types.ts"
	return UnusedModulesInput{
		Files:         []string{file},
		Usages:        []model.ModuleUsage{{Exports: exports}},
		IsEntryPoint:  func(string) bool { return false },
		IsToolingFile: func(string) bool { return false },
		SiblingUsages: []model.ModuleImport{{To: file, Names: model.ImportedNames{Names: []string{"default"}}}},
	}
}

func TestUnusedExportsInRecursiveSignatures(t *testing.T) {
	input := signatureUsageInput([]model.ExportedName{
		{Name: "Tree", TypeOnly: true, ExposedBy: []string{"Branch", "default"}},
		{Name: "Branch", TypeOnly: true, ExposedBy: []string{"Tree"}},
		{Name: "Leaf", TypeOnly: true, ExposedBy: []string{"Branch"}},
		{Name: "Detached", TypeOnly: true, ExposedBy: []string{"Island"}},
		{Name: "Island", TypeOnly: true, ExposedBy: []string{"Detached"}},
	})
	var unused []string
	for _, finding := range CheckUnusedModules(input) {
		unused = append(unused, finding.String("exportName"))
	}
	if !slices.Equal(unused, []string{"Detached", "Island"}) {
		t.Errorf("unused exports %v, want just the disconnected cycle", unused)
	}
}

func BenchmarkUnusedSignatureChain(benchmark *testing.B) {
	const typeCount = 1_000
	exports := make([]model.ExportedName, typeCount)
	owner := "default"
	for index := range exports {
		name := fmt.Sprintf("Type%d", index)
		exports[index] = model.ExportedName{Name: name, TypeOnly: true, ExposedBy: []string{owner}}
		owner = name
	}
	input := signatureUsageInput(exports)
	benchmark.ReportAllocs()
	for benchmark.Loop() {
		if len(CheckUnusedModules(input)) != 0 {
			benchmark.Fatal("all types are part of the default export's signature")
		}
	}
}
