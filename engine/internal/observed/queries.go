package observed

import (
	"crypto/sha256"
	"encoding/binary"
	"hash/maphash"
	"sync"
)

// RecordingID lets a lookup cache share answers only within the same recording.
type RecordingID struct{ seed maphash.Seed }

func CurrentRecording() RecordingID {
	if current := currentRecording.Load(); current != nil {
		return RecordingID{current.seed}
	}
	return RecordingID{}
}

// MissingGitRunner rechecks failed Windows PATH probes without listing parent directories.
const MissingGitRunner = "missing-git-executables"

// Answer is what a child process returned.
type Answer struct {
	// Status is the exit status, or -1 when the child did not exit by itself.
	Status int
	Stdout string
	Stderr string
	// Failure is why the child did not run to completion: a timeout, an output limit or a start error other than a
	// missing program. Empty for a child that ran, and for a program that does not exist.
	Failure string
}

// Digest identifies the answer.
func (answer Answer) Digest() [32]byte {
	hash := sha256.New()
	var length [8]byte
	for _, part := range []string{answer.Stdout, answer.Stderr, answer.Failure} {
		binary.LittleEndian.PutUint64(length[:], uint64(len(part)))
		hash.Write(length[:])
		hash.Write([]byte(part))
	}
	binary.LittleEndian.PutUint64(length[:], uint64(int64(answer.Status)))
	hash.Write(length[:])
	var digest [32]byte
	hash.Sum(digest[:0])
	return digest
}

// Runner runs a recorded query again.
type Runner func(directory string, args []string, options string) Answer

// Digester reads the file at path and returns the digest of what the check uses of it; ok is false when the file
// cannot be read that way.
type Digester func(path string, option string) (digest [32]byte, ok bool)

// Model works out what a child process answers by reading through this package: the engine's own version of a
// query whose child reads more than can be asked again cheaply. Its reads then stand for the query in a record. It
// reports false for a query it does not reproduce.
type Model func(directory string, args []string) (answer Answer, ok bool)

var registry struct {
	mutex     sync.RWMutex
	runners   map[string]Runner
	digesters map[string]Digester
	models    []Model
}

// RegisterRunner names the code that can repeat the queries it records. Packages call it from init.
func RegisterRunner(name string, runner Runner) {
	registry.mutex.Lock()
	defer registry.mutex.Unlock()
	if registry.runners == nil {
		registry.runners = map[string]Runner{}
	}
	registry.runners[name] = runner
}

// RunnerNamed is the registered runner, nil when there is none.
func RunnerNamed(name string) Runner {
	registry.mutex.RLock()
	defer registry.mutex.RUnlock()
	return registry.runners[name]
}

// RegisterDigester names a digester for ParsedBy. Packages call it from init.
func RegisterDigester(name string, digester Digester) {
	registry.mutex.Lock()
	defer registry.mutex.Unlock()
	if registry.digesters == nil {
		registry.digesters = map[string]Digester{}
	}
	registry.digesters[name] = digester
}

// DigesterNamed is the registered digester, nil when there is none.
func DigesterNamed(name string) Digester {
	registry.mutex.RLock()
	defer registry.mutex.RUnlock()
	return registry.digesters[name]
}

// RegisterModel adds a model. Packages call it from init.
func RegisterModel(model Model) {
	registry.mutex.Lock()
	defer registry.mutex.Unlock()
	registry.models = append(registry.models, model)
}

// Modelled is the answer of the first model that reproduces the query.
func Modelled(directory string, args []string) (Answer, bool) {
	registry.mutex.RLock()
	models := registry.models
	registry.mutex.RUnlock()
	for _, model := range models {
		if answer, ok := model(directory, args); ok {
			return answer, true
		}
	}
	return Answer{}, false
}

// Asking says that a child process is about to be asked in directory, and hands the question, still without its
// answer, to the follower of the record (Follow). Call it before the child starts, with what Asked will be given.
func Asking(runner string, directory string, args []string, options string) {
	recorder := currentRecording.Load()
	if recorder == nil {
		return
	}
	recorder.mutex.Lock()
	follower := recorder.follower
	recorder.mutex.Unlock()
	if follower != nil {
		follower(Query{Runner: runner, Directory: directory, Args: append([]string(nil), args...), Options: options})
	}
}

// Asked records the answer of a child process the check ran in directory. The runner must be registered.
func Asked(runner string, directory string, args []string, options string, answer Answer) {
	recorder := currentRecording.Load()
	if recorder == nil {
		return
	}
	query := Query{Runner: runner, Directory: directory, Args: append([]string(nil), args...), Options: options,
		Answer: answer.Digest(), Status: answer.Status, Failure: answer.Failure}
	recorder.mutex.Lock()
	recorder.queries = append(recorder.queries, query)
	recorder.mutex.Unlock()
}
