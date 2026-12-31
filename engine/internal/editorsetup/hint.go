package editorsetup

// The editor setup hint after a check, and the refresh of a listening editor.

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const (
	refreshWait = time.Second
	refreshPoll = 25 * time.Millisecond
)

// requestRefresh asks listening watches to refresh by deleting their registered signal files. A second CLI or the
// closing editor may already have removed one.
func requestRefresh(registrations []string) []string {
	requested := []string{}
	for _, registration := range registrations {
		if os.Remove(registration) == nil {
			requested = append(requested, registration)
		}
	}
	return requested
}

func regularFile(file string) (fs.FileInfo, bool) {
	info, err := observed.Lstat(file)
	return info, err == nil && info.Mode().IsRegular()
}

// refreshListeningEditor reports whether a live watch of root took the request. A missing editor or signal folder
// must not affect command results.
func (env *Env) refreshListeningEditor(root string, checkStartedAt time.Time) bool {
	directory, ok := env.SignalDirectory(root)
	if !ok {
		return false
	}
	rearmedDuringCheck := func(file string) bool {
		info, regular := regularFile(file)
		return !checkStartedAt.IsZero() && regular && info.ModTime().After(checkStartedAt)
	}
	registrations := env.RegisteredSignals(directory)
	if slices.ContainsFunc(registrations, rearmedDuringCheck) {
		return true
	}
	requested := requestRefresh(registrations)
	if len(requested) == 0 {
		info, err := observed.Lstat(directory)
		if err != nil || !info.IsDir() || time.Since(info.ModTime()) > refreshWait {
			return false
		}
	}
	// A live watch re-arms the signal it accepted, without making the terminal wait for its scan to finish. An orphan
	// cannot acknowledge a request, and older integrations with empty signal files still work.
	deadline := time.Now().Add(refreshWait)
	for {
		if slices.ContainsFunc(requested, func(file string) bool { _, regular := regularFile(file); return regular }) {
			return true
		}
		time.Sleep(refreshPoll)
		// A different check may have deleted the registration just before this one arrived.
		if len(requested) == 0 {
			rearmed := env.RegisteredSignals(directory)
			if slices.ContainsFunc(rearmed, rearmedDuringCheck) {
				return true
			}
			requested = requestRefresh(rearmed)
		}
		if !time.Now().Before(deadline) {
			return false
		}
	}
}

func workspaceAncestors(directory string) []string {
	ancestors := []string{}
	for folder := directory; ; folder = filepath.Dir(folder) {
		ancestors = append(ancestors, folder)
		if folder == filepath.Dir(folder) {
			return ancestors
		}
	}
}

// SetupHint is editorSetupHint: what a check says about editor diagnostics, "" for nothing. checkStartedAt may be zero.
func (env *Env) SetupHint(directory string, checkStartedAt time.Time, showSetup bool) string {
	ancestors := workspaceAncestors(directory)
	active := make([]bool, len(ancestors))
	var waiting sync.WaitGroup
	for index, folder := range ancestors {
		waiting.Go(func() { active[index] = env.refreshListeningEditor(folder, checkStartedAt) })
	}
	waiting.Wait()
	if slices.Contains(active, true) || !showSetup {
		return ""
	}
	editor := editorFromTerminal()
	if editor != "" && isProduct(editor) {
		configured := slices.IndexFunc(ancestors, env.hasWorkspaceTask)
		switch {
		case configured == 0:
			return "To show Loadwise findings in Problems, trust this workspace and allow automatic tasks, or start Loadwise: watch from Terminal → Run Task."
		case configured > 0:
			return "A parent folder has Loadwise diagnostics configured. In the workspace open in your editor, allow automatic tasks or run Loadwise: watch. If you opened a separate folder, run npx loadwise editor setup --no-extension there."
		}
		return "Show findings and quick fixes in your editor: npx loadwise editor setup (or add --no-extension for Problems only)"
	}
	if editor == "nvim" || editor == "helix" || editor == "emacs" {
		return "Enable Loadwise diagnostics with your built-in language client: npx loadwise editor setup --no-extension --editor " + editor
	}
	if editor != "" {
		return "Set up diagnostics for this editor: npx loadwise editor setup --editor " + editor
	}
	return "For editor diagnostics, see the available integrations: npx loadwise editor setup --help"
}
