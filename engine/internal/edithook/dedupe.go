package edithook

// GitHub Copilot, Grok Build and Devin also read Claude Code hook files, so one edit can start the hook twice: repeats
// are skipped, and the Claude-mode run steps aside for the host's own hook.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/checkrun"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const (
	defaultDedupeWindowMs = 10_000
	markerRetention       = time.Minute
	// Native hooks start with the first marker claim; a Claude-mode run that could be a duplicate waits this long so the
	// native run, which answers in the host's own format, always wins.
	yieldToNative = 400 * time.Millisecond
	// Every launcher `agent init` writes names the installed hook script by this path.
	installedHookScript = "node_modules/loadwise/agent/hooks/check-edited-file.mjs"
)

// Marker files are named by the first 32 hex digits of a SHA-256; the sweep touches nothing else in the folder.
var markerName = regexp.MustCompile(`^[0-9a-f]{32}$`)

var nativeHookFiles = []string{".github/hooks/loadwise.json", ".cursor/hooks.json", ".devin/hooks.v1.json"}

// Fields only other hosts put in the payload, with the native hook file `agent init` writes for that host.
var foreignHostFields = []struct{ field, hookFile string }{
	{"toolName", ".github/hooks/loadwise.json"},
	{"toolArgs", ".github/hooks/loadwise.json"},
	{"workspace_roots", ".cursor/hooks.json"},
	{"cursor_version", ".cursor/hooks.json"},
}

func (h *hook) dedupeWindowMs() int64 {
	configured, set := h.LookupEnv("LOADWISE_HOOK_DEDUPE_MS")
	if !set {
		return defaultDedupeWindowMs
	}
	number, ok := jskit.ToNumber(configured)
	if !ok || number != float64(int64(number)) || number < 0 {
		return defaultDedupeWindowMs
	}
	return int64(number)
}

// A private folder per user, so another account cannot pre-create it, point it elsewhere or read the markers.
func (h *hook) markerDirectory() string {
	if configured := h.Getenv("LOADWISE_HOOK_MARKER_DIR"); configured != "" {
		return h.absolute(configured)
	}
	return filepath.Join(checkrun.NodeTemporaryDirectory(h.Getenv), "loadwise-hook-"+ownerName())
}

func usableMarkerDirectory(directory string) bool {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return false
	}
	info, err := observed.Lstat(directory)
	return err == nil && info.IsDir() && private(info)
}

// removeStaleMarkers reports whether the folder could be read.
func removeStaleMarkers(directory string, window time.Duration) bool {
	retention := max(markerRetention, window)
	entries, err := observed.ReadDir(directory)
	if err != nil {
		return false
	}
	for _, entry := range entries {
		if !markerName.MatchString(entry.Name()) {
			continue
		}
		// Another run can remove or replace an entry at any moment; one failure must not stop the sweep.
		marker := filepath.Join(directory, entry.Name())
		if info, err := observed.Lstat(marker); err == nil && !info.IsDir() && time.Since(info.ModTime()) > retention {
			_ = os.Remove(marker)
		}
	}
	return true
}

// claim creates the marker; it never follows a link there.
func claim(marker string) error {
	file, err := os.OpenFile(marker, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	return file.Close()
}

// editDigest names one edit: the file and its content.
func editDigest(file string) (string, bool) {
	info, err := observed.Lstat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxHookInputBytes {
		return "", false
	}
	handle, err := observed.OpenNonBlocking(file)
	if err != nil {
		return "", false
	}
	defer handle.Close()
	if opened, err := handle.Stat(); err != nil || !opened.Mode().IsRegular() {
		return "", false
	}
	content, err := io.ReadAll(io.LimitReader(handle, maxHookInputBytes+1))
	if err != nil || len(content) > maxHookInputBytes {
		return "", false
	}
	sum := sha256.Sum256(append([]byte(file+"\x00"), content...))
	return hex.EncodeToString(sum[:]), true
}

// isRepeatedEdit is true when another run already took this exact edit recently.
func (h *hook) isRepeatedEdit(file string) bool {
	windowMs := h.dedupeWindowMs()
	if windowMs == 0 {
		return false
	}
	window := time.Duration(min(windowMs, int64(1<<53)/int64(time.Millisecond))) * time.Millisecond
	key, ok := editDigest(file)
	if !ok {
		return false
	}
	directory := h.markerDirectory()
	if !usableMarkerDirectory(directory) || !removeStaleMarkers(directory, window) {
		return false
	}
	marker := filepath.Join(directory, key[:32])
	if err := claim(marker); err == nil || !errors.Is(err, iofs.ErrExist) {
		return false
	}
	existing, err := observed.Lstat(marker)
	if err != nil || !existing.Mode().IsRegular() {
		return false
	}
	if time.Since(existing.ModTime()) < window {
		return true
	}
	// Only one hook may renew an expired marker. Recheck under the claim in case the previous owner finished between
	// the first look and this write.
	renewal := filepath.Join(directory, key[32:])
	if err := claim(renewal); err != nil {
		info, statError := observed.Lstat(renewal)
		return errors.Is(err, iofs.ErrExist) && statError == nil && time.Since(info.ModTime()) < window
	}
	defer os.Remove(renewal)
	current, err := observed.Lstat(marker)
	if err != nil || !current.Mode().IsRegular() {
		return false
	}
	if time.Since(current.ModTime()) < window {
		return true
	}
	now := time.Now()
	_ = os.Chtimes(marker, now, now)
	return false
}

// ancestors calls found for each folder from start upward until it answers.
func ancestors(start string, found func(directory string) bool) bool {
	for directory := start; ; directory = filepath.Dir(directory) {
		if found(directory) {
			return true
		}
		if filepath.Dir(directory) == directory {
			return false
		}
	}
}

// hasNativeLoadwiseHook lets the nearest copy of hookFile decide, as the host reads the one in its project.
func hasNativeLoadwiseHook(start, hookFile string) bool {
	loadwise := false
	ancestors(start, func(directory string) bool {
		file := filepath.Join(directory, filepath.FromSlash(hookFile))
		if !exists(file) {
			return false
		}
		content, err := observed.ReadFile(file)
		loadwise = err == nil && strings.Contains(string(content), installedHookScript)
		return true
	})
	return loadwise
}

// hasForeignHostHook: the payload is another host's, and that host's own Loadwise hook is installed.
func hasForeignHostHook(start string, input jsv.Value) bool {
	record, isObject := input.(*jsv.Object)
	if !isObject {
		return false
	}
	for _, foreign := range foreignHostFields {
		if record.Has(foreign.field) {
			return hasNativeLoadwiseHook(start, foreign.hookFile)
		}
	}
	return false
}

// yieldsToNativeHook makes the Claude-mode run step aside: at once for another host's payload when that host's own
// Loadwise hook is installed, after a short wait otherwise.
func (h *hook) yieldsToNativeHook(mode string, input jsv.Value) bool {
	if mode != "claude" || h.dedupeWindowMs() == 0 {
		return false
	}
	cwd, ok := h.sessionCwd(input)
	if !ok {
		return false
	}
	start := h.absolute(cwd)
	if hasForeignHostHook(start, input) {
		return true
	}
	native := ancestors(start, func(directory string) bool {
		for _, file := range nativeHookFiles {
			if exists(filepath.Join(directory, filepath.FromSlash(file))) {
				return true
			}
		}
		return false
	})
	if native {
		time.Sleep(yieldToNative)
	}
	return false
}
