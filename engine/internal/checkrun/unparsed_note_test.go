package checkrun

import (
	"path/filepath"
	"strings"
	"testing"
)

// The source scan and maintainability parse the file on their own, and both report it.
func TestAFileThatDoesNotParseIsNotedOnceByItsRelativePath(t *testing.T) {
	files := map[string]string{"package.json": `{"name":"p"}`, "tsconfig.json": `{"include":["src"]}`,
		"src/broken.ts": "export const a = ;\n", "src/other.ts": "export function run( {\n", "src/good.ts": "export const b = 1;\n"}
	for name, place := range map[string]struct{ folder, argument, prefix string }{
		"the project": {"", ".", ""}, "a folder of the working directory": {"app/", "app", "app/"},
	} {
		t.Run(name, func(t *testing.T) {
			placed := map[string]string{}
			for file, contents := range files {
				placed[place.folder+file] = contents
			}
			project := writeProject(t, placed)
			result := runMode(t, project, []string{place.argument, "--only", "perf,maint"})
			for _, file := range []string{"src/broken.ts", "src/other.ts"} {
				if count := strings.Count(result.Stderr, file+":"); count != 1 || !strings.Contains(result.Stderr, "Note: "+place.prefix+file+":") {
					t.Errorf("%s is noted %d times:\n%s", file, count, result.Stderr)
				}
			}
			if result.Code != invalidInputCode || strings.Contains(filepath.ToSlash(result.Stderr), filepath.ToSlash(project)) {
				t.Errorf("exit code %d, stderr\n%s", result.Code, result.Stderr)
			}
		})
	}
}
