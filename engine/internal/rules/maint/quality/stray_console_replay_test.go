package quality

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/replay"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	// A result is stored once the files it read are old enough for their time stamps to be trusted.
	storeLimit = 30 * time.Second
	storePause = 60 * time.Millisecond
)

func TestAFileInAnIgnoredFolderKeepsTheStoredLoggerSearch(t *testing.T) {
	for _, variable := range []string{"CI", "TF_BUILD", "JENKINS_URL", "TEAMCITY_VERSION", "CODEBUILD_BUILD_ID", "LOADWISE_NO_CACHE"} {
		t.Setenv(variable, "")
	}
	t.Setenv("LOADWISE_REPLAY", "1")
	base := t.TempDir()
	project := filepath.Join(base, "home", "project")
	write := func(name string, content string) {
		t.Helper()
		path := filepath.Join(project, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	isIgnored := func(file string, _ bool) bool {
		return strings.HasPrefix(file, "logs") || strings.HasPrefix(file, "tmp")
	}
	root := filepath.ToSlash(project)
	lacking := false
	// search is one check: whether it was answered from the store, and why its result was not stored.
	search := func() (replayed bool, note string) {
		t.Helper()
		attempt := replay.Begin(replay.Check{
			Cwd: project, Argv: []string{"check"}, PackageRoot: filepath.Join(base, "package"),
			Directory: filepath.Join(base, "cache", "check-replay"), Trusted: func() bool { return true },
		})
		if attempt == nil {
			t.Fatal("replay is off")
		}
		if attempt.Stored() != nil {
			return true, ""
		}
		inventory, err := system.ListFilesWithoutGit(observed.FS(), root, system.InventoryOptions{IsIgnored: isIgnored})
		if err != nil {
			t.Fatal(err)
		}
		lacking = lacksProjectLogger(observed.FS(), root+"/src/server.ts", ListLoggerFiles(root, inventory))
		attempt.Store(replay.Outcome{})
		return false, attempt.Note()
	}
	settle := func() {
		t.Helper()
		for deadline := time.Now().Add(storeLimit); ; time.Sleep(storePause) {
			replayed, note := search()
			switch {
			case replayed || note == "":
				return
			case strings.Contains(note, "on a volume whose time stamps cannot be trusted"):
				t.Skip(note)
			case time.Now().After(deadline):
				t.Fatalf("the result was never stored: %s", note)
			}
		}
	}

	write(".git/HEAD", "ref: refs/heads/main\n")
	write("package.json", `{"dependencies":{"express":"5.0.0"}}`)
	write("src/server.ts", "")
	write("logs/today/app.log", "")
	write("tmp/upload/a.txt", "")
	settle()
	if !lacking {
		t.Error("found a logger in a project without one")
	}

	write("logs/today/next.log", "")
	write("tmp/upload/logger.ts", "export const logger = build();")
	if replayed, _ := search(); !replayed {
		t.Error("a file in an ignored folder made the stored result unusable")
	}

	write("src/config/logger.ts", "export const logger = build();")
	settle()
	if lacking {
		t.Error("did not find the logger of the project")
	}
}
