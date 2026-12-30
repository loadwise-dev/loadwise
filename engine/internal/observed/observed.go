// Package observed records what a check reads from outside its own process: files, directory listings, existence
// probes and the answers of read-only child processes. internal/replay stores that record beside the check's result
// and replays the result only while everything in the record is unchanged.
//
// Every read of the disk in the packages the engine binary links goes through this package (internal/lintcheck
// enforces it), so the record is complete by construction. A path is recorded whether or not the read succeeded,
// with the answer where there is one: found or missing. Recording is off until Start, and then costs one map
// insert per call.
package observed

import (
	"errors"
	"fmt"
	"hash/maphash"
	"io/fs"
	"maps"
	"os"
	"sync"
	"sync/atomic"
)

// Kind says how much of a path the check depended on, and what the check was told about it.
type Kind uint16

const (
	// Entry is the path's existence, type, metadata or link target.
	Entry Kind = 1 << iota
	// Content is a file's bytes or a directory's listing.
	Content
	// Tree is every file and folder below a directory, read by a child process the engine cannot follow.
	Tree
	// Unanswered marks a question whose answer this package did not see. The answers below let a store tell whether
	// the disk still answers every question as the check heard it, which time stamps cannot tell for a name that
	// does not exist.
	Unanswered
	// Exists and Missing: something, or nothing, was at the path.
	Exists
	Missing
	// IsFile and NotFile: a file, followed through links, was or was not at the path.
	IsFile
	NotFile
	// IsDirectory and NotDirectory: the same for a directory.
	IsDirectory
	NotDirectory
)

// Query is one run of a read-only child process whose answer the check used.
type Query struct {
	// Runner names the code that ran it and can run it again (RegisterRunner).
	Runner    string
	Directory string
	Args      []string
	// Options is whatever else the runner needs to repeat the run.
	Options string
	Answer  [32]byte
	// Status is the exit status, or -1 when the child did not exit by itself.
	Status int
	// Failure is why the child did not run to completion, such as a timeout; such an answer is not repeatable.
	Failure string
}

// Digested is a file whose parsed content the check used, so that a rewrite which leaves that content alone need
// not count as a change.
type Digested struct {
	Path     string
	Digester string
	Option   string
}

// Effect is something a check did besides printing, which a replayed result must do again.
type Effect struct {
	Name     string
	Argument string
}

// Record is what one check observed.
type Record struct {
	// Paths are the observed paths as the check named them, absolute or relative to the working directory.
	Paths    map[string]Kind
	Queries  []Query
	Digested []Digested
	Effects  []Effect
	// Taint is the first thing that happened which a record cannot describe; a tainted check is never stored.
	Taint string
}

const shardCount = 64

type shard struct {
	mutex sync.Mutex
	paths map[string]Kind
}

// Publish the complete recording at once. A writer already in flight keeps its
// original seed and shards even if another recording has started.
var currentRecording atomic.Pointer[recording]

type recording struct {
	seed   maphash.Seed
	shards [shardCount]shard

	mutex sync.Mutex
	// follower is handed each question before it is asked.
	follower func(Query)
	queries  []Query
	digested []Digested
	effects  []Effect
	taint    string
}

// Start begins a new record, dropping any earlier one.
func Start() {
	recorder := &recording{seed: maphash.MakeSeed()}
	for index := range recorder.shards {
		recorder.shards[index].paths = map[string]Kind{}
	}
	currentRecording.Store(recorder)
}

// Follow has follower called with each question from now until Stop, before its child process starts (Asking) and
// on the goroutine that asks: for work on a question that can run beside the child instead of after the check.
func Follow(follower func(Query)) {
	recorder := currentRecording.Load()
	if recorder == nil {
		return
	}
	recorder.mutex.Lock()
	recorder.follower = follower
	recorder.mutex.Unlock()
}

// Stop ends the record and returns it. Without a Start it returns nil.
func Stop() *Record {
	recorder := currentRecording.Swap(nil)
	if recorder == nil {
		return nil
	}
	// Detach before copying. Late writers see nil and the final size is known before merging.
	var paths [shardCount]map[string]Kind
	pathCount := 0
	for index := range recorder.shards {
		current := &recorder.shards[index]
		current.mutex.Lock()
		paths[index], current.paths = current.paths, nil
		current.mutex.Unlock()
		pathCount += len(paths[index])
	}
	record := &Record{Paths: make(map[string]Kind, pathCount)}
	for _, entries := range paths {
		maps.Copy(record.Paths, entries)
	}
	recorder.mutex.Lock()
	defer recorder.mutex.Unlock()
	record.Queries, record.Digested, record.Effects, record.Taint = recorder.queries, recorder.digested, recorder.effects, recorder.taint
	recorder.queries, recorder.digested, recorder.effects = nil, nil, nil
	recorder.follower = nil
	return record
}

// Active reports whether a record is being made.
func Active() bool {
	return currentRecording.Load() != nil
}

func note(path string, kind Kind) {
	recorder := currentRecording.Load()
	if recorder == nil || path == "" {
		return
	}
	target := &recorder.shards[maphash.String(recorder.seed, path)%shardCount]
	target.mutex.Lock()
	// A late call after Stop finds no map: the output it could have changed is already printed.
	if target.paths != nil && target.paths[path]&kind != kind {
		target.paths[path] |= kind
	}
	target.mutex.Unlock()
}

// Path records that the check asked whether path exists, what it is or where it links to.
func Path(path string) {
	note(path, Entry|Unanswered)
}

// Read records that the check read the file or listed the directory at path.
func Read(path string) {
	note(path, Entry|Content|Unanswered)
}

// Found records the answer to whether anything is at path.
func Found(path string, found bool) {
	if found {
		note(path, Entry|Exists)
	} else {
		note(path, Entry|Missing)
	}
}

// File records the answer to whether a file is at path.
func File(path string, found bool) {
	if found {
		note(path, Entry|IsFile)
	} else {
		note(path, Entry|NotFile)
	}
}

// Directory records the answer to whether a directory is at path.
func Directory(path string, found bool) {
	if found {
		note(path, Entry|IsDirectory)
	} else {
		note(path, Entry|NotDirectory)
	}
}

// answered records a question about path with the outcome of the system call that answered it. A failure other than
// absence leaves the question unanswered.
func answered(path string, kind Kind, err error) {
	switch {
	case err == nil:
		note(path, kind|Exists)
	case errors.Is(err, fs.ErrNotExist):
		note(path, kind|Missing)
	default:
		note(path, kind|Unanswered)
	}
}

// Subtree records that a child process may read anything below the directory.
func Subtree(directory string) {
	note(directory, Entry|Content|Tree|Unanswered)
}

// Taint records that the check depended on something a record cannot describe, so its result must not be stored.
func Taint(reason string) {
	recorder := currentRecording.Load()
	if recorder == nil {
		return
	}
	recorder.mutex.Lock()
	if recorder.taint == "" {
		recorder.taint = reason
	}
	recorder.mutex.Unlock()
}

// Did records an effect that a replayed result repeats.
func Did(name string, argument string) {
	recorder := currentRecording.Load()
	if recorder == nil {
		return
	}
	recorder.mutex.Lock()
	recorder.effects = append(recorder.effects, Effect{Name: name, Argument: argument})
	recorder.mutex.Unlock()
}

// StderrEffect names a line a check printed to stderr by itself, ahead of its result.
const StderrEffect = "stderr"

// CleanStderr takes out of a line what a terminal would run. The shared system package sets it; it imports this one.
var CleanStderr = func(line string) string { return line }

// Stderr is console.error for a line that does not travel with the check's result: a replayed result prints it again.
func Stderr(line string) {
	line = CleanStderr(line)
	fmt.Fprintln(os.Stderr, line)
	Did(StderrEffect, line)
}

// ParsedBy records that the check used the file at path only through what the named digester extracts from it.
// The file must also be read through this package.
func ParsedBy(path string, digester string, option string) {
	recorder := currentRecording.Load()
	if recorder == nil {
		return
	}
	recorder.mutex.Lock()
	recorder.digested = append(recorder.digested, Digested{Path: path, Digester: digester, Option: option})
	recorder.mutex.Unlock()
}
