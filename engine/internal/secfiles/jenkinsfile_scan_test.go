package secfiles

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

func TestJenkinsfilesAreScannedAndShownAGroovyExample(t *testing.T) {
	t.Cleanup(scanservice.EnableGit())
	root := filepath.ToSlash(t.TempDir())
	if err := os.WriteFile(filepath.Join(root, "Jenkinsfile"), []byte("node {\n  sh \"git checkout ${env.BRANCH_NAME}\"\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, finding := range ScanProjectFiles(Options{FS: osvfs.FS(), CurrentDirectory: root, Roots: []string{root}}).Findings {
		if finding.RuleID() != "jenkinsfile-script-injection" {
			continue
		}
		language := ""
		if value, ok := finding.Get("example"); ok {
			if example, isObject := value.(*rule.Object); isObject {
				language = example.String("language")
			}
		}
		if finding.Line() != 2 || language != "groovy" {
			t.Errorf("line %d, example language %q", finding.Line(), language)
		}
		return
	}
	t.Error("the Jenkinsfile was not reported")
}
