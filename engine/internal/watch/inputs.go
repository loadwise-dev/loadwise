package watch

// check-watch-inputs.ts: the folder watch, the files polled by name (configs may be links or sit outside the tree),
// and what is left out of both.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/fswatch"
)

const filePollInterval = 250 * time.Millisecond

// rewatchInterval spaces the attempts to watch a folder whose watch ended.
const rewatchInterval = time.Second

type inputs struct {
	root    string
	rerun   func()
	failed  func(error)
	outputs []fs.FileInfo
	// polling says once that the tree is reread instead of watched.
	polling     func()
	pollingSaid sync.Once
	treePolling atomic.Bool
	// tree belongs to the polling goroutine once it runs. It is nil while the folder is gone.
	tree treeWatch
	// lost is set when the folder's watch ends, as when the folder is removed.
	lost atomic.Bool

	mutex sync.Mutex
	polls map[string]*polledFile
	stop  chan struct{}
	done  chan struct{}
}

// inputEvents is what a watch of the inputs reports back.
type inputEvents struct {
	rerun   func()
	failed  func(error)
	polling func()
}

type polledFile struct {
	path     string
	info     fs.FileInfo
	external bool
	change   int64
}

func inputKey(path string) string {
	if isWindows {
		return strings.ToLower(filepath.Clean(path))
	}
	return filepath.Clean(path)
}

// outputFiles are the regular files the watch's own output goes to.
func outputFiles(streams ...*os.File) []fs.FileInfo {
	var outputs []fs.FileInfo
	for _, stream := range streams {
		if stream == nil {
			continue
		}
		if info, err := stream.Stat(); err == nil && info.Mode().IsRegular() {
			outputs = append(outputs, info)
		}
	}
	return outputs
}

func watchInputs(root string, files []string, outputs []fs.FileInfo, events inputEvents) (*inputs, error) {
	watched := &inputs{root: root, rerun: events.rerun, failed: events.failed, outputs: outputs, polling: events.polling,
		polls: map[string]*polledFile{}, stop: make(chan struct{}), done: make(chan struct{})}
	tree, err := watched.watchRoot()
	if err != nil {
		return nil, err
	}
	watched.tree = tree
	watched.update(files)
	go watched.poll()
	return watched, nil
}

func (i *inputs) close() {
	close(i.stop)
	<-i.done
	if i.tree != nil {
		i.tree.close()
	}
}

func (i *inputs) watchRoot() (treeWatch, error) {
	i.treePolling.Store(false)
	return watchTree(i.root, treeListener{changed: i.changed, failed: i.watchFailed, polling: i.sayPolling})
}

func (i *inputs) sayPolling() {
	i.treePolling.Store(true)
	i.pollingSaid.Do(func() {
		if i.polling != nil {
			i.polling()
		}
	})
}

// watchFailed hears of the folder watch. One that ended is made again; any other failure ends the watch.
func (i *inputs) watchFailed(err error) {
	if !errors.Is(err, fswatch.ErrWatchTerminated) {
		i.failed(err)
		return
	}
	i.lost.Store(true)
	i.rerun()
}

// rewatch watches the folder again once it can be read.
func (i *inputs) rewatch() {
	if i.tree != nil {
		i.tree.close()
		i.tree = nil
	}
	if _, err := observed.ReadDir(i.root); err != nil {
		return
	}
	i.lost.Store(false)
	tree, err := i.watchRoot()
	switch {
	case err == nil:
		i.tree = tree
		i.rerun()
	case errors.Is(err, fs.ErrNotExist) || errors.Is(err, fs.ErrPermission):
		// The folder is still being removed or made.
		i.lost.Store(true)
	default:
		i.failed(err)
	}
}

func (i *inputs) isOutput(path string) bool {
	if len(i.outputs) == 0 {
		return false
	}
	target, err := observed.Stat(path)
	if err != nil {
		return false
	}
	for _, output := range i.outputs {
		if os.SameFile(output, target) {
			return true
		}
	}
	return false
}

// isIgnoredPath reports whether an ignored folder holds the path or is the path.
func isIgnoredPath(root, path string) bool {
	relative, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	segments := strings.Split(filepath.ToSlash(relative), "/")
	// The marker can turn a source tree into an ignored virtual environment. Only its ancestors can hide it.
	if count := len(segments); count >= 2 && segments[count-2] == "venv" && strings.ToLower(segments[count-1]) == "pyvenv.cfg" {
		segments = segments[:count-2]
	}
	folder := ""
	for _, segment := range segments {
		if folder != "" {
			folder += "/"
		}
		folder += segment
		if system.IgnoredFolderName(segment) || system.IsBuildOutputFolder(observed.FS(), filepath.ToSlash(root), folder) {
			return true
		}
		if segment == "venv" {
			if _, err := observed.Stat(filepath.Join(root, filepath.FromSlash(folder), "pyvenv.cfg")); err == nil {
				return true
			}
		}
	}
	return false
}

// changed hears of the folder watch; "" means anything may have changed.
func (i *inputs) changed(path string) {
	if path != "" {
		i.mutex.Lock()
		file, polled := i.polls[inputKey(path)]
		if polled {
			// The fallback tree snapshot sees only metadata already covered by pollFiles.
			if i.treePolling.Load() {
				i.mutex.Unlock()
				return
			}
			// A native event can reveal a rewrite with unchanged metadata. Consume the new
			// state here so the next file poll does not also request a scan.
			file.refresh()
		}
		i.mutex.Unlock()
		if !polled && isIgnoredPath(i.root, path) || i.isOutput(path) {
			return
		}
	}
	i.rerun()
}

// update replaces the files polled by name.
func (i *inputs) update(files []string) {
	next := map[string]string{}
	for _, file := range files {
		next[inputKey(file)] = file
	}
	i.mutex.Lock()
	defer i.mutex.Unlock()
	for key := range i.polls {
		if _, kept := next[key]; !kept {
			delete(i.polls, key)
		}
	}
	for key, file := range next {
		if _, polled := i.polls[key]; !polled {
			relative, err := filepath.Rel(i.root, file)
			entry := &polledFile{path: file, external: err != nil || !filepath.IsLocal(relative)}
			entry.refresh()
			i.polls[key] = entry
		}
	}
}

func (file *polledFile) refresh() bool {
	info, err := observed.Stat(file.path)
	if err != nil {
		info = nil
	} else {
		// On Windows, SameFile loads identity lazily. Capture it before the path can be replaced.
		os.SameFile(info, info)
	}
	changed := !sameState(info, file.info)
	file.info = info
	// No tree event covers a same-size rewrite outside the root when a tool restores mtime.
	if file.external && info != nil && info.Mode().IsRegular() {
		if current := externalChangeTime(file.path, info); current != 0 {
			changed = changed || file.change != 0 && current != file.change
			file.change = current
		}
	} else {
		file.change = 0
	}
	return changed
}

// sameState compares what a change of a file changes. A link is followed, so retargeting it shows as another file.
func sameState(current, previous fs.FileInfo) bool {
	if current == nil || previous == nil {
		return current == nil && previous == nil
	}
	return current.Size() == previous.Size() && current.ModTime().Equal(previous.ModTime()) &&
		current.Mode() == previous.Mode() && os.SameFile(current, previous)
}

func (i *inputs) poll() {
	defer close(i.done)
	ticker := time.NewTicker(filePollInterval)
	defer ticker.Stop()
	var attempted time.Time
	for {
		select {
		case <-i.stop:
			return
		case <-ticker.C:
		}
		if i.lost.Load() && time.Since(attempted) >= rewatchInterval {
			attempted = time.Now()
			i.rewatch()
		}
		if i.pollFiles() {
			i.rerun()
		}
	}
}

func (i *inputs) pollFiles() bool {
	i.mutex.Lock()
	defer i.mutex.Unlock()
	changed := false
	for _, file := range i.polls {
		if file.refresh() && !i.isOutput(file.path) {
			changed = true
		}
	}
	return changed
}
