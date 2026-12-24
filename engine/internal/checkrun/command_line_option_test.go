package checkrun

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCommandLineOptionInConfigDoesNotStopTheScan(t *testing.T) {
	packageRoot, err := filepath.Abs("../../..")
	if err != nil {
		t.Fatal(err)
	}
	const note = "Option 'watch' can only be specified on command line. Ignored."
	for _, name := range []string{"check", "perf", "rel", "maint", "a11y"} {
		t.Run(name, func(t *testing.T) {
			project := writeProject(t, map[string]string{
				"package.json":  `{"name":"watched","dependencies":{"react":"19.0.0"}}`,
				"tsconfig.json": `{"compilerOptions":{"watch":true,"strict":true,"jsx":"preserve"},"include":["src"]}`,
				"src/a.tsx":     "import {unused} from './b';\nexport const Card = () => <img src=\"logo.png\" />;\n",
				"src/b.ts":      "export const unused = 1;\n",
			})
			t.Chdir(project)
			run := RunStandalone
			if name == "check" {
				run = Run
			}
			result, err := run(Options{Cwd: project, Argv: []string{name}, PackageRoot: packageRoot, Getenv: modeEnvironment(t.TempDir())})
			if err != nil {
				t.Fatal(err)
			}
			if result.Code == 2 || strings.Contains(result.Stderr, "Invalid compiler configuration") {
				t.Fatalf("exit %d, stderr %q", result.Code, result.Stderr)
			}
			if count := strings.Count(result.Stderr+result.Stdout, note); count != 1 {
				t.Fatalf("the note appears %d times in %q", count, result.Stderr)
			}
		})
	}
}
