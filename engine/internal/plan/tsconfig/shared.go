package tsconfig

import (
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/plan/files"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

// SharedParses parses each config once for a check, whoever asks first: the discovery and the scan ask about the same
// configs, and each parse walks all the folders its include list covers. It is safe for concurrent use.
type SharedParses struct {
	host    *osHost
	mutex   sync.Mutex
	results map[string]func() sharedParse
}

// sharedParse is what Parse answers, with the folders that parse could not read.
type sharedParse struct {
	parsed   *Parsed
	err      error
	failures map[string]error
}

// NewSharedParses returns the parses of one check, on the file system OSHostSharingFS describes.
func NewSharedParses(currentDirectory string, directories *files.Directories, sharedFS vfs.FS) *SharedParses {
	return &SharedParses{
		host:    OSHostSharingFS(currentDirectory, directories, sharedFS).(*osHost),
		results: map[string]func() sharedParse{},
	}
}

// Host returns a host whose Parse answers from the shared parses. It reports the unreadable folders of the configs
// parsed through it and of no others, so that a scan names only its own.
func (shared *SharedParses) Host() Host {
	return &sharedHost{osHost: shared.host, shared: shared}
}

// Start parses the configs in the background. A panic is dropped here and raised for whoever asks for that config.
func (shared *SharedParses) Start(configFiles []string) {
	go func() {
		defer func() { _ = recover() }()
		ParseAll(configFiles, shared.Host())
	}()
}

func (shared *SharedParses) parse(configFile string) sharedParse {
	shared.mutex.Lock()
	result, known := shared.results[configFile]
	if !known {
		result = sync.OnceValue(func() sharedParse {
			host := &sharedHost{osHost: shared.host}
			parsed, err := ParseWithExtensions(configFile, host, ComponentExtensions)
			return sharedParse{parsed: parsed, err: err, failures: host.SourceDirectoryFailures()}
		})
		shared.results[configFile] = result
	}
	shared.mutex.Unlock()
	return result()
}

// sharedHost answers from the caches of an osHost and keeps a record of unreadable folders of its own.
type sharedHost struct {
	*osHost
	failureRecord
	shared *SharedParses
}

func (host *sharedHost) parse(configFile string) (*Parsed, error) {
	result := host.shared.parse(configFile)
	for path, err := range result.failures {
		host.recordSourceFailure(path, err)
	}
	return result.parsed, result.err
}
