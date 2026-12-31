package syntaxops

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The expected readings are what TypeScript 6.0.3 read from the same files, by paths in the project.
func TestTsconfigIsReadAsTheTypeScriptCompilerReadsIt(t *testing.T) {
	sources := map[string]string{"src/a.ts": "export const a = 1;\n", "src/b.ts": "export const b = 2;\n", "other/c.ts": ""}
	both := []string{"src/a.ts", "src/b.ts"}
	every := []string{"other/c.ts", "src/a.ts", "src/b.ts"}
	cases := []struct {
		name          string
		config        string
		files         map[string]string
		wantFiles     []string
		wantExtended  []string
		hasReferences bool
	}{
		{name: "comments and trailing commas", files: map[string]string{"tsconfig.json": "// comment\n{ /* block */ \"include\": [\"src\",], \"compilerOptions\": { \"strict\": true, }, }\n"}, wantFiles: both},
		{name: "include with exclude", files: map[string]string{"tsconfig.json": `{ "include": ["**/*.ts"], "exclude": ["other"] }`}, wantFiles: both},
		{name: "explicit files", files: map[string]string{"tsconfig.json": `{ "files": ["src/b.ts"] }`}, wantFiles: []string{"src/b.ts"}},
		{name: "references only", files: map[string]string{"tsconfig.json": `{ "files": [], "references": [{ "path": "./other" }] }`}, wantFiles: []string{}, hasReferences: true},
		{name: "extends chain", files: map[string]string{
			"tsconfig.json":    `{ "extends": "./base/middle.json" }`,
			"base/middle.json": `{ "extends": ["./root.json"] }`,
			"base/root.json":   `{ "include": ["../src"] }`,
		}, wantFiles: both, wantExtended: []string{"base/middle.json", "base/root.json"}},
		{name: "missing base", files: map[string]string{"tsconfig.json": `{ "extends": "@missing/base", "include": ["src"] }`}, wantFiles: both},
		{name: "broken syntax", files: map[string]string{"tsconfig.json": `{ "include": ["src"`}, wantFiles: both},
		{name: "not an object", files: map[string]string{"tsconfig.json": "nonsense"}, wantFiles: every},
		{name: "empty", files: map[string]string{"tsconfig.json": ""}, wantFiles: every},
		{name: "JavaScript config", config: "jsconfig.json", files: map[string]string{"jsconfig.json": `{ "include": ["src"] }`, "src/d.js": ""}, wantFiles: []string{"src/a.ts", "src/b.ts", "src/d.js"}},
		{name: "missing config"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			project := t.TempDir()
			write := func(files map[string]string) {
				for name, text := range files {
					path := filepath.Join(project, filepath.FromSlash(name))
					if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			write(sources)
			write(each.files)
			config := each.config
			if config == "" {
				config = "tsconfig.json"
			}
			result, err := tsconfig(tsconfigInput{Config: filepath.Join(project, config)})
			if err != nil {
				t.Fatal(err)
			}
			reading := result.(tsconfigResult)
			relative := func(files []string) []string {
				if files == nil {
					return nil
				}
				paths := []string{}
				for _, file := range files {
					path, err := filepath.Rel(project, filepath.FromSlash(file))
					if err != nil {
						t.Fatal(err)
					}
					paths = append(paths, filepath.ToSlash(path))
				}
				slices.Sort(paths)
				return paths
			}
			got := relative(reading.Files)
			// A config that does not exist lists no files at all, which differs from an empty list.
			if (got == nil) != (each.wantFiles == nil) || !slices.Equal(got, each.wantFiles) {
				t.Errorf("files %#v, want %#v", got, each.wantFiles)
			}
			if extended := relative(reading.ExtendedFiles); !slices.Equal(extended, each.wantExtended) {
				t.Errorf("extended %v, want %v", extended, each.wantExtended)
			}
			if reading.HasReferences != each.hasReferences {
				t.Errorf("hasReferences %v", reading.HasReferences)
			}
		})
	}
}
