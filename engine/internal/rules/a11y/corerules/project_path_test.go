package corerules

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestProjectPathAcrossCheckouts(t *testing.T) {
	const repository = "/Users/dev/app-corpus/site"
	const page = "/client/subscribe.html"
	for _, directory := range []string{repository, "/Users/dev/app", "/other/checkout"} {
		files := countingScanFiles{
			FS: vfstest.FromMap(map[string]string{
				repository + "/.git": "gitdir: /repos/site",
				repository + page:    "",
			}, true),
			scan: &rule.Scan{CurrentDirectory: directory},
		}
		context := &RuleContext{Document: &template.MarkupDocument{File: repository + page}, FileSystem: files}
		if actual := projectPath(context); actual != page {
			t.Errorf("from %s: got %q, want %q", directory, actual, page)
		}
	}
}

func TestProjectPathSkipsExternalVolumeProbes(t *testing.T) {
	for _, file := range []string{"//./nul/vfs/App.tsx", "//server/share/App.tsx"} {
		// No backing filesystem: looking for a repository on either volume would panic.
		files := countingScanFiles{scan: &rule.Scan{CurrentDirectory: "C:/work"}}
		context := &RuleContext{Document: &template.MarkupDocument{File: file}, FileSystem: files}
		if actual := projectPath(context); actual != file {
			t.Errorf("got %q, want %q", actual, file)
		}
	}
}
