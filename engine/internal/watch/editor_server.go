package watch

// What the language server (internal/editorserver) shares with the watch: ending a scan's whole process tree, and
// hearing a terminal check ask the editor to scan again.

import (
	"os/exec"
	"path/filepath"
	"slices"
)

// EditorCompilerDependencies uses the same compiler resolution as --watch.
// Local and explicit projects already have watches. A covering project and
// any nearer candidate lie outside the folder, so they need exact watches too.
func EditorCompilerDependencies(root, project string, previous []string) []string {
	var config string
	if project == "" {
		config = projectConfig(root)
	} else {
		config = filepath.Join(root, project)
		if !isRegularFile(config) {
			return nil
		}
	}
	if config == "" {
		covering, files, err := coveringDependencies(root)
		// Keep watching an ancestor during a delete/restore, but do not register
		// speculative paths for a standalone folder. Registration restarts the scan.
		if covering == "" && err == nil && !slices.ContainsFunc(files, isRegularFile) {
			known := make(map[string]bool, len(previous))
			for _, path := range previous {
				known[inputKey(path)] = true
			}
			return slices.DeleteFunc(files, func(path string) bool { return !known[inputKey(path)] })
		}
		return files
	}
	files, _ := compilerDependencies(config)
	return files
}

// Tree is the processes of one scan.
type Tree struct{ processes *processTree }

// StartTree starts command so that everything it starts can be ended with it.
func StartTree(command *exec.Cmd) (*Tree, error) {
	processes, err := startTree(command)
	if err != nil {
		return nil, err
	}
	return &Tree{processes}, nil
}

// Stop ends the running tree; exited is closed once command has been waited for.
func (tree *Tree) Stop(command *exec.Cmd, exited <-chan struct{}) {
	tree.processes.stop(command, exited, true)
}

// Close ends what a scan that exited by itself left running and frees the tree.
func (tree *Tree) Close() {
	tree.processes.verify(true)
	tree.processes.release()
}

// ListenForEditorRefresh calls request each time a check asks, until the returned function is called.
func ListenForEditorRefresh(root string, getenv func(string) string, request func()) (stop func()) {
	return listenForEditorRefresh(root, getenv, request).close
}
