package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestCycleThroughGeneratedBarrelIsReportedAtTheAuthoredImport(t *testing.T) {
	const reExport = "export * from './service';\n"
	for _, test := range []struct {
		name, header, want string
	}{
		{"generated index", "// created from 'create-ts-index'\n\n", "service.ts"},
		{"written index", "// The public surface of the module.\n", "index.ts"},
	} {
		files := vfstest.FromMap(map[string]string{"/app/index.ts": test.header + reExport}, true)
		findings := CheckGraph(GraphInput{
			Files: []string{"index.ts", "service.ts"},
			Edges: []model.ModuleEdge{
				{From: "index.ts", To: "service.ts", Line: 3, Column: 1},
				{From: "service.ts", To: "index.ts", Line: 1, Column: 1},
			},
			GeneratedBarrel: GeneratedBarrel(files, "/app"),
		})
		if len(findings) != 1 || findings[0].File() != test.want {
			t.Errorf("%s: findings = %v, want one at %s", test.name, findings, test.want)
		}
	}
}

// A generated header over a long commented module once made the barrel check run without end.
func TestGeneratedModuleWithCodeIsNoBarrel(t *testing.T) {
	text := "// generated\n" + strings.Repeat("/* note */\nexport * from './a';\n", 200) + "const value = 1;\n"
	files := vfstest.FromMap(map[string]string{"/app/index.ts": text}, true)
	if GeneratedBarrel(files, "/app")("index.ts") {
		t.Error("a module with code of its own is not a barrel")
	}
}

func TestOnlyFilesOfACycleAreReadForTheirHeader(t *testing.T) {
	CheckGraph(GraphInput{
		Files: []string{"a.ts", "b.ts"},
		Edges: []model.ModuleEdge{{From: "a.ts", To: "b.ts", Line: 1, Column: 1}},
		GeneratedBarrel: func(file string) bool {
			t.Errorf("read %s, which is in no cycle", file)
			return false
		},
	})
}
