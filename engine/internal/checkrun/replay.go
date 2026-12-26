package checkrun

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// EditorRefresh names the editor refresh among the effects a check records (internal/observed), which a replayed
// result repeats: a listening editor must hear of every check, whether it scanned or not.
const EditorRefresh = "editor-refresh"

// LauncherEffect names what a check asked of the Node launcher among its recorded effects, which a replayed result
// asks again.
const LauncherEffect = "launcher-request"

// RecordLauncher adds what the finished check asks of the launcher to its record. A crash is not repeatable, so such a
// check is not stored.
func RecordLauncher(request LauncherRequest) {
	if request.CrashReport {
		observed.Taint("a checker failed unexpectedly")
	}
	if request.EditorHint == nil {
		return
	}
	encoded, err := json.Marshal(request)
	if err != nil {
		observed.Taint("the launcher request cannot be stored: " + err.Error())
		return
	}
	observed.Did(LauncherEffect, string(encoded))
}

// SendLauncher asks the launcher again for what RecordLauncher recorded.
func SendLauncher(recorded string, getenv func(string) string) {
	var request LauncherRequest
	if err := json.Unmarshal([]byte(recorded), &request); err == nil {
		request.Send(getenv)
	}
}

// RefreshEditor is the editor refresh of the check that Options describe, for the folder it checked.
func RefreshEditor(options Options, directory string) {
	context := &Context{Options: options, Getenv: options.Getenv}
	if context.Getenv == nil {
		context.Getenv = os.Getenv
	}
	context.notifyEditor(directory)
}

// ReplayDirectory is where stored check results live, beside the scan cache's folder and under its rules: trusted
// is false when another user could have written there, and then nothing is replayed or stored. On Windows these
// rules know no owner; who owns the folder and who may write in it is asked where it is made (privatedir.Open).
func ReplayDirectory(options Options) (directory string, trusted bool) {
	context := &Context{Options: options, Getenv: options.Getenv}
	if context.Getenv == nil {
		context.Getenv = os.Getenv
	}
	directory = context.replayDirectory()
	return directory, trustedCacheDirectory(directory, context.Getenv("LOCALAPPDATA"))
}

// replayDirectory is check-replay under the cache root: LOADWISE_SCAN_CACHE_ROOT, else the user's cache folder.
func (c *Context) replayDirectory() string {
	root := c.Getenv("LOADWISE_SCAN_CACHE_ROOT")
	if root == "" || !filepath.IsAbs(root) {
		root = c.defaultCacheDirectory()
	}
	directory := filepath.Join(root, "check-replay")
	if !filepath.IsAbs(directory) {
		directory = filepath.Join(c.Options.Cwd, directory)
	}
	return directory
}

// defaultCacheDirectory is defaultCacheDirectory of lib/security/deps/osv.ts.
func (c *Context) defaultCacheDirectory() string {
	home, _ := os.UserHomeDir()
	var base string
	switch runtime.GOOS {
	case "windows":
		base = c.Getenv("LOCALAPPDATA")
		if base == "" {
			base = filepath.Join(home, "AppData", "Local")
		}
	case "darwin":
		base = filepath.Join(home, "Library", "Caches")
	default:
		base = c.Getenv("XDG_CACHE_HOME")
		if base == "" {
			base = filepath.Join(home, ".cache")
		}
	}
	return filepath.Join(base, "loadwise")
}

// trustedCacheDirectory holds no ancestor another user could replace and, on Windows, lies inside the user's profile.
func trustedCacheDirectory(directory, localAppData string) bool {
	if !trustedAncestors(directory) {
		return false
	}
	current, missing := directory, []string{}
	for {
		if _, err := observed.Lstat(current); err == nil {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			return false
		}
		missing = append([]string{filepath.Base(current)}, missing...)
		current = parent
	}
	parent, ok := realpath(current)
	if !ok {
		return false
	}
	canonical := filepath.Join(append([]string{parent}, missing...)...)
	if !insideWindowsProfile(canonical, localAppData) {
		return false
	}
	return canonical == directory || trustedAncestors(canonical)
}

// insideWindowsProfile is true off Windows.
func insideWindowsProfile(canonical, localAppData string) bool {
	if runtime.GOOS != "windows" {
		return true
	}
	home, _ := os.UserHomeDir()
	for _, root := range []string{home, localAppData} {
		if root == "" || !filepath.IsAbs(root) {
			continue
		}
		real, ok := realpath(root)
		if !ok {
			continue
		}
		if !strings.HasSuffix(real, string(filepath.Separator)) {
			real += string(filepath.Separator)
		}
		if strings.HasPrefix(canonical, real) {
			return true
		}
	}
	return false
}

func trustedAncestors(directory string) bool {
	customRoot := filepath.Dir(directory)
	for current := directory; ; current = filepath.Dir(current) {
		info, err := observed.Lstat(current)
		if err == nil {
			isCacheDirectory := current == directory
			if !trustedAncestor(info, isCacheDirectory || current == customRoot, isCacheDirectory) {
				return false
			}
		} else if !os.IsNotExist(err) {
			return false
		}
		if filepath.Dir(current) == current {
			return true
		}
	}
}
