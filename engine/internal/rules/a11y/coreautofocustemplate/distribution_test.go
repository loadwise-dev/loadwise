package coreautofocustemplate

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

type templateCopyFS struct{ vfs.FS }

func (templateCopyFS) LoadwiseScan() *rule.Scan { return &rule.Scan{CurrentDirectory: "/project"} }

func TestDistributionTemplateRequiresMatchingSource(t *testing.T) {
	const template = `<form><label>Email<input name="email" type="email"></label></form>`
	const config = `{"compilerOptions":{"outDir":"./dist-views"}}`
	for _, test := range []struct {
		file, source, config string
		copied               bool
	}{
		{"pkg/dist-views/index.html", template, config, true},
		{"/project/pkg/dist-views/index.html", template, config, true},
		{"pkg/dist-views/index.html", template + " ", config, false},
		{"pkg/dist-views/index.html", template, `{"compilerOptions":{"outDir":"other"}}`, false},
		{"pkg/dist-views/index.html", template, "", false},
		{"pkg/views/index.html", template, config, false},
		{"pkg/dist-views/../views/index.html", template, config, false},
	} {
		// A bare email field is context wherever it stands; one to sign in with only in the copy.
		for _, heading := range []string{"", "<h1>Sign in</h1>"} {
			files := templateCopyFS{vfstest.FromMap(map[string]string{
				"/project/pkg/tsconfig.json": test.config, "/project/pkg/views/index.html": heading + test.source,
			}, true)}
			findings, skip := AnalyzeTemplateFile(files, test.file, heading+template, nil)
			if skip != "" || len(findings) == 0 {
				t.Fatalf("%s got no findings, skip %q", test.file, skip)
			}
			for _, finding := range findings {
				if (finding.String("contextualReason") != "") != (test.copied || heading == "") {
					t.Errorf("%s %s expected copy %v, got %q", test.file, finding.RuleID(), test.copied, finding.String("contextualReason"))
				}
			}
		}
	}
}
