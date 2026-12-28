package checkrun

import (
	"path/filepath"
	"testing"
)

func TestUnusedDismissalsReuseSourceTrees(t *testing.T) {
	t.Run("read only", func(t *testing.T) { checkDismissalPass(t, false) })
	t.Run("after baseline write", func(t *testing.T) { checkDismissalPass(t, true) })
}

func checkDismissalPass(t *testing.T, writeBaseline bool) {
	t.Helper()
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	project := writeProject(t, map[string]string{
		"package.json":  `{"name":"sample","private":true}`,
		"tsconfig.json": `{"compilerOptions":{"strict":true},"include":["src"]}`,
		"src/value.ts": `// loadwise-reviewed explicit-any -- former annotation
export const value: number = 1;
// loadwise-reviewed explicit-any -- deliberate annotation
export const other: any = 2;
`,
	})
	t.Chdir(project)
	options := Options{
		Cwd: project, PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir()),
		Argv: []string{"check", "--json", "--only", "maint", "--report-unused-dismissals"},
	}
	if writeBaseline {
		options.Argv = append(options.Argv, "--write-baseline")
	}
	scan, err := scanCheck(options, nil)
	if err != nil {
		t.Fatal(err)
	}
	before := scan.context.Session.Work()
	report, err := scan.context.scanUnusedDismissals()
	if err != nil {
		t.Fatal(err)
	}
	if len(report.unused) != 1 || report.unused[0].line != 1 || report.unused[0].dismissedRule != "explicit-any" {
		t.Fatalf("unexpected unused dismissals %+v, stderr %q", report.unused, report.stderr)
	}
	after := scan.context.Session.Work()
	if writeBaseline {
		if before.FileLoads != after.FileLoads {
			t.Fatalf("second scan used a stale session after writing a baseline, before %+v, after %+v", before, after)
		}
		return
	}
	if before.Parses == 0 || before.Parses != after.Parses || before.FileLoads >= after.FileLoads {
		t.Fatalf("second scan should request the cached trees, before %+v, after %+v", before, after)
	}
}
