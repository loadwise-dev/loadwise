package quality

import (
	"os"
	"path/filepath"
	"testing"
)

// A package folder without its own package.json, inside a folder that has one. The expected answers are
// TypeScript's: it reads the outer manifest only for some module resolutions, and then offers no preview.
func TestStrictnessPreviewWithOuterPackageManifest(t *testing.T) {
	cases := []struct {
		name, options, source string
		offered               bool
	}{
		{"default resolution", ``, "export const x = 1;", true},
		{"relative import", ``, "import { y } from './b';\nexport const x = y;", true},
		{"bare import under exports", ``, "import { z } from 'zed';\nexport const x = z;", false},
		{"nodenext", `,"module":"nodenext"`, "export const x = 1;", false},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			parent := t.TempDir()
			config := `{"compilerOptions":{"types":[],"strict":false` + test.options + `},"files":["main.ts"]}`
			for file, text := range map[string]string{
				"package.json": "{}", "app/tsconfig.json": config, "app/main.ts": test.source, "app/b.ts": "export const y = 1;",
			} {
				path := filepath.Join(parent, filepath.FromSlash(file))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			root := filepath.ToSlash(filepath.Join(parent, "app"))
			column := float64(len(`{"compilerOptions":{"types":[],`) + 1)

			preview, offered := StrictnessPreview(root, root+"/tsconfig.json", config, 1, column)

			if offered != test.offered {
				t.Errorf("offered %v (%q), want %v", offered, preview.Note, test.offered)
			}
		})
	}
}
