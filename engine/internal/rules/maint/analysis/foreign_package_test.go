package analysis

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestFileOfForeignComposerPackage(t *testing.T) {
	const project = `{"name": "school/sis", "type": "application", "authors": [{"name": "Ana Lima"}]}`
	const library = `{"name": "pdfmaker/wrapper", "type": "library", "authors": [{"name": "Max Roth"}]}`
	const source = "export function run(options) { if (options) { return 1 } return 0 }\n"
	const file = "classes/pdfmaker/wrapper/command.js"
	for _, sample := range []struct {
		name, libraryManifest string
		want                  string
	}{
		{"package of other authors", library, foreignPackageReason},
		{"package of the project's author", strings.Replace(library, "Max Roth", "Ana Lima", 1), ""},
		{"package of the project's vendor", strings.Replace(library, "pdfmaker/", "school/", 1), ""},
	} {
		files := vfstest.FromMap(map[string]string{
			"/repo/composer.json":                          project,
			"/repo/classes/pdfmaker/wrapper/composer.json": sample.libraryManifest,
			"/repo/classes/pdfmaker/wrapper/LICENSE":       "MIT License\n\nCopyright (c) 2014 Max Roth\n",
		}, true)
		finding := rule.NewFinding(file, 1, 1, "deep-control-flow", "")
		findings := []*rule.Finding{finding}
		ContextualizeVendoredModule(files, parseSource(source), "/repo", file, findings)
		if got := findings[0].String("contextualReason"); got != sample.want {
			t.Errorf("%s: got %q", sample.name, got)
		}
		if finding.String("contextualReason") != "" {
			t.Errorf("%s: the cached finding changed", sample.name)
		}
	}
}
