package polyglot

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPHPFileOfForeignComposerPackage(t *testing.T) {
	const project = `{"name": "school/sis", "type": "application", "authors": [{"name": "Ana Lima"}]}`
	const library = `{"name": "pdfmaker/wrapper", "type": "library", "authors": [{"name": "Max Roth"}]}`
	const file = "classes/pdfmaker/wrapper/Command.php"
	for _, sample := range []struct {
		name, libraryManifest, want string
	}{
		{"package of other authors", library, foreignPackageReason},
		{"package of the project's author", strings.Replace(library, "Max Roth", "Ana Lima", 1), ""},
		{"package of the project's vendor", strings.Replace(library, "pdfmaker/", "school/", 1), ""},
	} {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeFiles(t, root, map[string]string{
			"composer.json":                          project,
			"classes/pdfmaker/wrapper/composer.json": sample.libraryManifest,
			"classes/pdfmaker/wrapper/LICENSE":       "MIT License\n\nCopyright (c) 2014 Max Roth\n",
			file:                                     "<?php\nclass Command {}\n",
		})
		scanned := &scan{request: Request{Root: root}}
		findings := []finding{{File: file, Line: 2, RuleID: "deep-control-flow"}}
		scanned.markForeignPackage(file, findings)
		if findings[0].ContextualReason != sample.want {
			t.Errorf("%s: got %q", sample.name, findings[0].ContextualReason)
		}
	}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(target, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}
