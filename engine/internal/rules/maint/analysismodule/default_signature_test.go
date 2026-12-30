package analysismodule

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rules/maint/rootunused"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
)

func TestDefaultExportSignatureUsage(t *testing.T) {
	const header = "export interface Input { value: string }\nexport type Unused = number\n"
	for _, sample := range []struct {
		source string
		unused []string
	}{
		{"export default function read(input: Input) { return input.value }", []string{"Unused"}},
		{"export default (input: Input) => input.value", []string{"Unused"}},
		{"const read = (input: Input) => input.value; export default read", []string{"Unused"}},
		{"export default () => { const local: Input = {value: 'ok'}; return local.value }", []string{"Input", "Unused"}},
		{"const read = (input: Input) => input.value; export default 1", []string{"Input", "Unused"}},
	} {
		source := createSourceFile("/repo/read.ts", header+sample.source)
		module := collectModuleUsage(source, "read.ts", model.ModuleResolver{})
		findings := rootunused.CheckUnusedModules(rootunused.UnusedModulesInput{
			Files:         []string{"read.ts"},
			Usages:        []model.ModuleUsage{module},
			SiblingUsages: []model.ModuleImport{{To: "read.ts", Names: model.ImportedNames{Names: []string{"default"}}}},
			IsEntryPoint:  func(string) bool { return false },
			IsToolingFile: func(string) bool { return false },
		})
		var unused []string
		for _, finding := range findings {
			unused = append(unused, finding.String("exportName"))
		}
		if !slices.Equal(unused, sample.unused) {
			t.Errorf("%s: unused exports %v, want %v", sample.source, unused, sample.unused)
		}
	}
}
