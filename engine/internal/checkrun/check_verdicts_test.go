package checkrun

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

func testFlavor() nodepath.Flavor {
	if runtime.GOOS == "windows" {
		return nodepath.Win32
	}
	return nodepath.Posix
}

func testStateEnv(base string) func(string) string {
	return func(key string) string {
		if key == "LOCALAPPDATA" || key == "XDG_STATE_HOME" {
			return base
		}
		return ""
	}
}

func makeHistoryStore(t *testing.T, stateBase, root, suffix string) {
	t.Helper()
	sum := sha256.Sum256([]byte(root))
	dir := filepath.Join(stateBase, "loadwise", "review-history", hex.EncodeToString(sum[:])+suffix)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
}

func findingObj(file string) *jsv.Object {
	obj := jsv.NewObject()
	obj.Set("file", file)
	return obj
}

func TestVerdictGuardNoStore(t *testing.T) {
	stateBase := t.TempDir()
	project := t.TempDir()
	src := filepath.Join(project, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	if guard.Detected() {
		t.Fatal("expected Detected()=false when review-history does not exist")
	}
	if fn := guard.remembered(project); fn != nil {
		_ = fn(findingObj("src/index.ts"))
	}
	if guard.Detected() {
		t.Fatal("expected Detected()=false after checking finding with no store")
	}
}

func TestVerdictGuardEmptyHistoryDirDoesNotTrigger(t *testing.T) {
	stateBase := t.TempDir()
	project := t.TempDir()
	src := filepath.Join(project, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stateBase, "loadwise", "review-history"), 0o700); err != nil {
		t.Fatal(err)
	}
	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	fn := guard.remembered(project)
	if fn == nil {
		t.Fatal("expected remembered callback when review-history exists")
	}
	if got := fn(findingObj("src/index.ts")); got != "" {
		t.Fatalf("expected empty verdict string, got %q", got)
	}
	if guard.Detected() {
		t.Fatal("expected Detected()=false when no root hash matches")
	}
}

func TestVerdictGuardDetectsSuffixesAndAncestors(t *testing.T) {
	for _, suffix := range []string{"", ".agent", ".reversal"} {
		for _, onAncestor := range []bool{false, true} {
			name := "suffix=" + suffix
			if suffix == "" {
				name = "suffix=default"
			}
			if onAncestor {
				name += "/ancestor"
			} else {
				name += "/dir"
			}
			t.Run(name, func(t *testing.T) {
				stateBase := t.TempDir()
				project := t.TempDir()
				pkg := filepath.Join(project, "packages", "app")
				src := filepath.Join(pkg, "src")
				if err := os.MkdirAll(src, 0o755); err != nil {
					t.Fatal(err)
				}
				target := src
				if onAncestor {
					target = project
				}
				makeHistoryStore(t, stateBase, target, suffix)

				guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
				fn := guard.remembered(pkg)
				if fn == nil {
					t.Fatal("expected remembered callback when review-history exists")
				}
				if got := fn(findingObj("src/index.ts")); got != "" {
					t.Fatalf("expected empty verdict string, got %q", got)
				}
				if !guard.Detected() {
					t.Fatalf("expected Detected()=true for store on %s (suffix %q)", target, suffix)
				}
			})
		}
	}
}

func TestVerdictGuardConservativeOnBadRealpath(t *testing.T) {
	stateBase := t.TempDir()
	project := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stateBase, "loadwise", "review-history"), 0o700); err != nil {
		t.Fatal(err)
	}
	guard := newVerdictGuard(testStateEnv(stateBase), testFlavor())
	guard.realpathFn = func(string) (string, bool) { return "", false }
	fn := guard.remembered(project)
	_ = fn(findingObj("missing/index.ts"))
	if !guard.Detected() {
		t.Fatal("expected Detected()=true when realpath fails")
	}
}
