package checkrun

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/lwconfig"
)

// reviewStorage is a run of a project whose reports go to state. Both the inbox and the folder for single reports are
// taken from the environment.
func reviewStorage(t *testing.T) (context *Context, project, state string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project, state = filepath.Join(base, "project"), filepath.Join(base, "state")
	for _, folder := range []string{filepath.Join(project, "src"), state} {
		if err := os.MkdirAll(folder, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(project, "package.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	storeIn(t, state)
	return &Context{Getenv: os.Getenv, Env: StandaloneEnv(project), check: &lwconfig.CheckOptions{Directory: project}}, project, state
}

func storeIn(t *testing.T, folder string) {
	for _, name := range []string{"LOCALAPPDATA", "XDG_STATE_HOME", "TMPDIR"} {
		t.Setenv(name, folder)
	}
}

func requireEmpty(t *testing.T, folder string) {
	t.Helper()
	if entries, err := os.ReadDir(folder); err != nil || len(entries) > 0 {
		t.Errorf("%s holds %v (%v)", folder, entries, err)
	}
}

func TestReviewReportsArePrivateAndExact(t *testing.T) {
	context, project, state := reviewStorage(t)
	const document = `{"report":{"findings":[{"message":"original source text"}]}}`
	for name, save := range map[string]func(directory, document string) (string, error){
		"inbox": context.savePendingReview, "a folder of its own": context.saveTemporaryReport,
	} {
		first, firstErr := save(project, document)
		second, secondErr := save(project, document)
		if firstErr != nil || secondErr != nil || filepath.Dir(first) == filepath.Dir(second) {
			t.Fatalf("%s: %s, %s (%v, %v)", name, first, second, firstErr, secondErr)
		}
		if text, err := os.ReadFile(first); err != nil || string(text) != document {
			t.Errorf("%s holds %q (%v)", name, text, err)
		}
		if entries, err := os.ReadDir(filepath.Dir(first)); err != nil || len(entries) != 1 {
			t.Errorf("%s: beside the report %v (%v)", name, entries, err)
		}
		if name == "a folder of its own" && filepath.Dir(filepath.Dir(first)) != state {
			t.Errorf("%s is %s", name, first)
		}
		for _, path := range []string{first, filepath.Dir(first)} {
			if info, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
				t.Errorf("%s: others can open %s (%v)", name, path, err)
			}
		}
	}
	if entries, err := os.ReadDir(project); err != nil || len(entries) != 2 {
		t.Errorf("the project holds %v (%v)", entries, err)
	}
}

func TestReviewStorageInsideTheProjectIsRefused(t *testing.T) {
	context, project, _ := reviewStorage(t)
	// A missing folder is not made there either.
	storeIn(t, filepath.Join(project, "state"))
	if _, err := context.savePendingReview(project, "{}"); err == nil || !strings.Contains(err.Error(), "must be outside the project") {
		t.Errorf("inbox in a new folder: %v", err)
	}
	if err := os.Mkdir(filepath.Join(project, "state"), 0o700); err != nil {
		t.Fatalf("a refused inbox made its folder: %v", err)
	}
	for _, directory := range []string{project, filepath.Join(project, "src")} {
		if _, err := context.savePendingReview(directory, "{}"); err == nil || !strings.Contains(err.Error(), "must be outside the project") {
			t.Errorf("inbox for %s: %v", directory, err)
		}
		if _, err := context.saveTemporaryReport(directory, "{}"); err == nil || !strings.Contains(err.Error(), "must be stored outside the project") {
			t.Errorf("report for %s: %v", directory, err)
		}
	}
	requireEmpty(t, filepath.Join(project, "state"))
}

func TestLinkedReviewStorageIsRefusedAndNamed(t *testing.T) {
	context, project, state := reviewStorage(t)
	link := filepath.Join(filepath.Dir(state), "linked-state")
	stateSetting, reportSetting := "XDG_STATE_HOME", "TMPDIR"
	if runtime.GOOS == "windows" {
		stateSetting, reportSetting = "LOCALAPPDATA", "LOCALAPPDATA"
		if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, state).CombinedOutput(); err != nil {
			t.Skipf("no junction: %s", output)
		}
	} else if err := os.Symlink(state, link); err != nil {
		t.Fatal(err)
	}
	storeIn(t, link)
	if _, err := context.savePendingReview(project, "{}"); err == nil || !strings.HasPrefix(err.Error(), "Linked Loadwise state base. Set "+stateSetting+" ") {
		t.Errorf("inbox: %v", err)
	}
	if _, err := context.saveTemporaryReport(project, "{}"); err == nil || !strings.HasPrefix(err.Error(), "Linked Loadwise report base. Set "+reportSetting+" ") {
		t.Errorf("report: %v", err)
	}
	requireEmpty(t, state)
}

func TestOversizedReviewWritesNothing(t *testing.T) {
	context, _, state := reviewStorage(t)
	if message := context.deliverReview(strings.Repeat("x", maxReviewReportBytes+1)); !strings.Contains(message, "exceeds the size limit") {
		t.Errorf("message %q", message)
	}
	requireEmpty(t, state)
}
