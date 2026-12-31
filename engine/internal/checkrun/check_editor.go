package checkrun

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

var watchSignal = regexp.MustCompile(`^watch-[0-9a-f]{32}$`)

// notifyEditor is called by each checker child of a check on the checked folder after printing its report: it asks a
// listening editor watch to refresh by deleting its registered signal files. Failures are ignored, so a report never
// fails over an editor.
func (c *Context) notifyEditor(input string) {
	observed.Did(EditorRefresh, input)
	if c.Getenv("LOADWISE_EDITOR_SCAN") == "1" || c.Getenv("LOADWISE_SKIP_EDITOR_REFRESH") == "1" {
		return
	}
	canonical, ok := realpath(input)
	if !ok {
		return
	}
	root := canonical
	if info, err := os.Stat(canonical); err != nil {
		return
	} else if !info.IsDir() {
		root = filepath.Dir(canonical)
	}
	signals, ok := c.signalDirectory(root)
	if !ok {
		return
	}
	requestRefresh(registeredSignals(signals))
	cwd, ok := realpath(c.Options.Cwd)
	if !ok {
		return
	}
	relative, err := filepath.Rel(cwd, root)
	if err != nil || relative == "." || filepath.IsAbs(relative) || relative == ".." ||
		strings.HasPrefix(relative, ".."+string(filepath.Separator)) {
		return
	}
	if signals, ok := c.signalDirectory(cwd); ok {
		requestRefresh(registeredSignals(signals))
	}
}

// signalDirectory is signalDirectory of notify-editor.ts: the private temp folder keyed by the user and the folder.
func (c *Context) signalDirectory(root string) (string, bool) {
	canonical, ok := realpath(root)
	if !ok {
		return "", false
	}
	user := strconv.Itoa(os.Getuid())
	if runtime.GOOS == "windows" {
		canonical = jskit.ToLowerCase(canonical)
		if user = c.Getenv("USERPROFILE"); user == "" {
			user, _ = os.UserHomeDir()
		}
	}
	temp, ok := realpath(nodeTemporaryDirectory(c.Getenv))
	if !ok {
		return "", false
	}
	key := sha256.Sum256([]byte(user + "\x00" + canonical))
	return filepath.Join(temp, "loadwise-"+hex.EncodeToString(key[:])), true
}

// nodeTemporaryDirectory is os.tmpdir() of Node.
func nodeTemporaryDirectory(getenv func(string) string) string {
	var path string
	if runtime.GOOS == "windows" {
		path = getenv("TEMP")
		if path == "" {
			path = getenv("TMP")
		}
		if path == "" {
			root := getenv("SystemRoot")
			if root == "" {
				root = getenv("windir")
			}
			path = root + `\temp`
		}
		if len(path) > 1 && strings.HasSuffix(path, `\`) && !strings.HasSuffix(path, `:\`) {
			path = path[:len(path)-1]
		}
		return path
	}
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		if path = getenv(name); path != "" {
			break
		}
	}
	if path == "" {
		path = "/tmp"
	}
	if len(path) > 1 && strings.HasSuffix(path, "/") {
		path = path[:len(path)-1]
	}
	return path
}

// registeredSignals is registeredSignals of notify-editor.ts: the signal files of a private signal folder.
func registeredSignals(directory string) []string {
	info, err := os.Lstat(directory)
	if err != nil || !info.IsDir() || !privateDirectory(info) {
		return nil
	}
	entries, err := os.ReadDir(directory)
	if err != nil {
		return nil
	}
	var signals []string
	for _, entry := range entries {
		if entry.Type().IsRegular() && watchSignal.MatchString(entry.Name()) {
			signals = append(signals, filepath.Join(directory, entry.Name()))
		}
	}
	return signals
}

func requestRefresh(signals []string) {
	for _, signal := range signals {
		_ = os.Remove(signal)
	}
}
