package checkrun

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/nodepath"
)

var verdictStoreSuffixes = [...]string{"", ".agent", ".reversal"}

// verdictGuard detects whether any checked finding may be affected by a saved
// Loadwise review-history verdict store. Because Go does not yet replay saved
// verdicts, detecting any matching (or unreadable/symlinked) store causes
// checkrun.Run to fall back to the Node CLI via *Unsupported.
type verdictGuard struct {
	historyBase string
	flavor      nodepath.Flavor
	realpathFn  func(string) (string, bool)
	noStore     bool
	detected    atomic.Bool

	mu      sync.Mutex
	checked map[string]bool
}

func newVerdictGuard(getenv func(string) string, flavor nodepath.Flavor) *verdictGuard {
	guard := &verdictGuard{
		flavor:     flavor,
		realpathFn: realpath,
		checked:    make(map[string]bool),
	}
	base := stateHome(getenv)
	if base == "" {
		guard.detected.Store(true)
		return guard
	}
	loadwiseDir := filepath.Join(base, "loadwise")
	historyBase := filepath.Join(loadwiseDir, "review-history")
	guard.historyBase = historyBase

	for _, dir := range []string{base, loadwiseDir, historyBase} {
		info, err := os.Lstat(dir)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				// Missing store directory means no saved verdicts exist.
				guard.noStore = true
				return guard
			}
			guard.detected.Store(true)
			return guard
		}
		if info.Mode()&os.ModeSymlink != 0 {
			guard.detected.Store(true)
			return guard
		}
	}
	return guard
}

// stateHome mirrors lib/shared/fix/history-store.ts stateHome().
func stateHome(getenv func(string) string) string {
	var configured string
	if runtime.GOOS == "windows" {
		configured = getenv("LOCALAPPDATA")
	} else {
		configured = getenv("XDG_STATE_HOME")
	}
	if configured != "" && filepath.IsAbs(configured) {
		return configured
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return ""
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(home, "AppData", "Local")
	}
	return filepath.Join(home, ".local", "state")
}

// remembered implements finish.Env.Remembered. It always returns "" so the
// finisher proceeds normally unless a store is detected, in which case
// checkrun.Run returns *Unsupported after childRuns completes.
func (g *verdictGuard) remembered(fileBase string) func(finding *jsv.Object) string {
	if g.noStore || g.detected.Load() {
		return nil
	}
	return func(finding *jsv.Object) string {
		if g.detected.Load() {
			return ""
		}
		var dir string
		if file, ok := finding.Get("file").(string); ok && file != "" {
			dir = g.flavor.Dirname(g.flavor.Resolve(fileBase, file))
		} else {
			dir = g.flavor.Resolve(fileBase)
		}
		g.checkDirectory(dir)
		return ""
	}
}

func (g *verdictGuard) checkDirectory(dir string) {
	g.mu.Lock()
	if g.checked[dir] {
		g.mu.Unlock()
		return
	}
	g.checked[dir] = true
	g.mu.Unlock()

	g.checkAncestors(dir)
	if g.detected.Load() {
		return
	}
	real, ok := g.realpathFn(dir)
	if !ok {
		g.detected.Store(true)
		return
	}
	if real != dir {
		g.checkAncestors(real)
	}
}

func (g *verdictGuard) checkAncestors(start string) {
	for current := start; ; {
		if g.hasStoreFor(current) {
			g.detected.Store(true)
			return
		}
		parent := g.flavor.Dirname(current)
		if parent == current {
			return
		}
		current = parent
	}
}

func (g *verdictGuard) hasStoreFor(root string) bool {
	sum := sha256.Sum256([]byte(root))
	hash := hex.EncodeToString(sum[:])
	for _, suffix := range verdictStoreSuffixes {
		_, err := os.Lstat(filepath.Join(g.historyBase, hash+suffix))
		if err == nil {
			return true
		}
		if !errors.Is(err, os.ErrNotExist) {
			return true
		}
	}
	return false
}

// Detected reports whether any checked finding may have saved review verdicts
// (or the store could not be safely inspected).
func (g *verdictGuard) Detected() bool {
	return g.detected.Load()
}
