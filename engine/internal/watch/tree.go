package watch

// The watch of the project's folder, on the file watcher of the compiler (fswatch). Windows and macOS watch the whole
// tree with one handle and ignored folders are filtered from what it reports. Linux registers each folder itself, so
// ignored subtrees are never walked. When the system has no watches left, the folder is read again every interval.

import (
	"errors"
	"io/fs"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/fswatch"
)

const isWindows = runtime.GOOS == "windows"

// pollInterval is the shortest pause between reads of a tree the system cannot watch.
var pollInterval = time.Second

// pollCostFactor spaces the reads of a huge tree: the pause lasts at least this many times as long as one read took,
// so rereading does not keep the disk busy.
const pollCostFactor = 10

func pollPause(lastRead time.Duration) time.Duration {
	return max(pollInterval, pollCostFactor*lastRead)
}

// readTree is snapshotTree, which a test slows down.
var readTree = snapshotTree

// pollingNote is what the watch says, once, when it falls back to rereading the tree.
func pollingNote(system string) string {
	limit := "Raise the limit"
	if system == "linux" {
		limit += " (fs.inotify.max_user_watches on Linux)"
	}
	return "Note: The system has no file watches left, so Loadwise rereads the project to find changes. " + limit +
		" for faster updates."
}

// treeWatch reports changes below its root until it is closed.
type treeWatch interface{ close() }

// treeListener is told of changes; path is "" when any file may have changed.
type treeListener struct {
	changed func(path string)
	failed  func(err error)
	// polling is told when the tree is reread because the system has no watches left.
	polling func()
}

// watchTree starts the watch the system does best. It fails when the root cannot be read.
func watchTree(root string, listener treeListener) (treeWatch, error) {
	if _, err := observed.ReadDir(root); err != nil {
		return nil, err
	}
	var watch treeWatch
	var err error
	if runtime.GOOS == "linux" {
		watch, err = watchFolders(root, fswatch.Inotify(), listener)
	} else {
		watch, err = watchRecursively(root, listener)
	}
	if err != nil && outOfWatches(err) {
		return pollTree(root, listener), nil
	}
	return watch, err
}

func outOfWatches(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, fswatch.ErrUnavailable)
}

type recursiveWatch struct{ watch fswatch.Watch }

func (w recursiveWatch) close() { _ = w.watch.Close() }

func watchRecursively(root string, listener treeListener) (treeWatch, error) {
	watch, err := fswatch.Default().WatchDirectory(root, func(events []fswatch.Event, err error) {
		for _, event := range events {
			listener.changed(event.Path)
		}
		switch {
		case err == nil:
		case errors.Is(err, fswatch.ErrOverflow):
			listener.changed("")
		default:
			listener.failed(err)
		}
	}, fswatch.WithRecursive())
	if err != nil {
		return nil, err
	}
	return recursiveWatch{watch}, nil
}

// prunedFolder reports whether the folder name below parent is left unwatched. A nested build folder can become source
// when its sibling manifest is removed, so only folders whose classification cannot change are pruned.
func prunedFolder(root, parent, name string) bool {
	return system.IgnoredFolderName(name) ||
		(parent == root && system.IsBuildOutputFolder(observed.FS(), filepath.ToSlash(root), name))
}

type folderRegistration struct {
	fswatch.Watch
	folder string
}

type folderEvent struct {
	*folderRegistration
	path string
	err  error
}

// folderWatch holds one watch for each folder. Its events are handled on its own goroutine, which alone changes the
// set of watches.
type folderWatch struct {
	root     string
	backend  fswatch.Watcher
	listener treeListener
	watches  map[string]*folderRegistration
	// fallback replaces the watches once the system has none left.
	fallback treeWatch

	mutex  sync.Mutex
	queue  []folderEvent
	wake   chan struct{}
	stop   chan struct{}
	closed chan struct{}
}

func watchFolders(root string, backend fswatch.Watcher, listener treeListener) (treeWatch, error) {
	watch := &folderWatch{root: root, backend: backend, listener: listener, watches: map[string]*folderRegistration{},
		wake: make(chan struct{}, 1), stop: make(chan struct{}), closed: make(chan struct{})}
	if err := watch.add(root); err != nil {
		watch.remove(root)
		return nil, err
	}
	go watch.run()
	return watch, nil
}

func (w *folderWatch) close() {
	close(w.stop)
	<-w.closed
}

func (w *folderWatch) enqueue(event folderEvent) {
	w.mutex.Lock()
	w.queue = append(w.queue, event)
	w.mutex.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *folderWatch) take() []folderEvent {
	w.mutex.Lock()
	defer w.mutex.Unlock()
	queued := w.queue
	w.queue = nil
	return queued
}

func (w *folderWatch) run() {
	defer close(w.closed)
	defer func() {
		w.remove(w.root)
		if w.fallback != nil {
			w.fallback.close()
		}
	}()
	for {
		select {
		case <-w.stop:
			return
		case <-w.wake:
			for _, event := range w.take() {
				w.handle(event)
			}
		}
	}
}

func (w *folderWatch) handle(event folderEvent) {
	// A deletion can reinstall a recreated folder before the old watch's termination reaches the queue.
	if w.fallback != nil || w.watches[event.folder] != event.folderRegistration {
		return
	}
	switch {
	case event.err == nil:
		w.changed(event.path)
	case errors.Is(event.err, fswatch.ErrOverflow):
		// Folders created meanwhile were missed, so every watch is made again.
		w.remove(w.root)
		w.register(w.root)
		w.listener.changed("")
	case event.folder == w.root:
		w.listener.failed(event.err)
	default:
		w.remove(event.folder)
	}
}

func (w *folderWatch) changed(path string) {
	if path != w.root {
		if prunedFolder(w.root, filepath.Dir(path), filepath.Base(path)) {
			return
		}
		info, err := observed.Lstat(path)
		isDirectory := err == nil && info.IsDir()
		// An event naming a folder says it was created, moved or removed, so a watch of that name is stale.
		if _, watched := w.watches[path]; watched {
			w.remove(path)
		}
		if isDirectory {
			w.register(path)
		}
	}
	w.listener.changed(path)
}

// register watches a folder that appeared while the watch runs.
func (w *folderWatch) register(folder string) {
	err := w.add(folder)
	switch {
	case err == nil:
	case outOfWatches(err):
		w.remove(w.root)
		w.fallback = pollTree(w.root, w.listener)
	default:
		w.listener.failed(err)
	}
}

func (w *folderWatch) remove(directory string) {
	prefix := strings.TrimSuffix(directory, string(filepath.Separator)) + string(filepath.Separator)
	for watched, watch := range w.watches {
		if watched == directory || strings.HasPrefix(watched, prefix) {
			_ = watch.Close()
			delete(w.watches, watched)
		}
	}
}

func (w *folderWatch) add(directory string) error {
	pending := []string{directory}
	for index := 0; index < len(pending); index++ {
		folder := pending[index]
		if _, watched := w.watches[folder]; watched {
			continue
		}
		entries, err := w.watchFolder(folder)
		if err == nil {
			pending = w.appendSubfolders(pending, folder, entries)
			continue
		}
		w.remove(folder)
		switch {
		case folder == w.root || outOfWatches(err):
			return err
		case errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR):
		case errors.Is(err, fs.ErrPermission):
			// An unreadable folder is skipped, as the scan skips it.
		default:
			return err
		}
	}
	return nil
}

func (w *folderWatch) appendSubfolders(pending []string, folder string, entries []fs.DirEntry) []string {
	for _, entry := range entries {
		if entry.IsDir() && !prunedFolder(w.root, folder, entry.Name()) {
			pending = append(pending, filepath.Join(folder, entry.Name()))
		}
	}
	return pending
}

func (w *folderWatch) watchFolder(folder string) ([]fs.DirEntry, error) {
	registration := &folderRegistration{folder: folder}
	watch, err := w.backend.WatchDirectory(folder, func(events []fswatch.Event, err error) {
		for _, event := range events {
			w.enqueue(folderEvent{folderRegistration: registration, path: event.Path})
		}
		if err != nil {
			w.enqueue(folderEvent{folderRegistration: registration, err: err})
		}
	})
	if err != nil {
		return nil, err
	}
	registration.Watch = watch
	w.watches[folder] = registration
	return observed.ReadDir(folder)
}

type polledEntry struct {
	mode     fs.FileMode
	size     int64
	modified time.Time
}

type polledTree struct {
	stop   chan struct{}
	closed chan struct{}
}

func (p *polledTree) close() {
	close(p.stop)
	<-p.closed
}

// pollTree reads the tree again and again and reports what differs.
func pollTree(root string, listener treeListener) treeWatch {
	tree := &polledTree{stop: make(chan struct{}), closed: make(chan struct{})}
	if listener.polling != nil {
		listener.polling()
	}
	started := time.Now()
	previous := readTree(root)
	pause := pollPause(time.Since(started))
	go func() {
		defer close(tree.closed)
		for {
			select {
			case <-tree.stop:
				return
			case <-time.After(pause):
			}
			started := time.Now()
			current := readTree(root)
			pause = pollPause(time.Since(started))
			var changed []string
			for path, entry := range current {
				if old, known := previous[path]; !known || old != entry {
					changed = append(changed, path)
				}
			}
			for path := range previous {
				if _, kept := current[path]; !kept {
					changed = append(changed, path)
				}
			}
			slices.Sort(changed)
			for _, path := range changed {
				listener.changed(path)
			}
			previous = current
		}
	}()
	return tree
}

func snapshotTree(root string) map[string]polledEntry {
	snapshot := map[string]polledEntry{}
	pending := []string{root}
	for index := 0; index < len(pending); index++ {
		entries, err := observed.ReadDir(pending[index])
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() && prunedFolder(root, pending[index], entry.Name()) {
				continue
			}
			path := filepath.Join(pending[index], entry.Name())
			info, err := entry.Info()
			if err != nil {
				continue
			}
			if entry.IsDir() {
				pending = append(pending, path)
				snapshot[path] = polledEntry{mode: info.Mode()}
				continue
			}
			snapshot[path] = polledEntry{mode: info.Mode(), size: info.Size(), modified: info.ModTime()}
		}
	}
	return snapshot
}
