package files

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

// gitResult is GitResult of git.ts. A status of -1 is `null`: git did not start or ran out of buffer.
type gitResult struct {
	status   int
	stdout   string
	stderr   string
	err      error
	notFound bool
}

const (
	defaultGitBuffer = 1 << 20
	listingBuffer    = 128 << 20
)

// listingArguments is listWorkingTree's query: `-s -v` gives each tracked entry its mode and tags untracked ones `? `.
var listingArguments = []string{"ls-files", "-s", "-v", "--cached", "--others", "--exclude-standard", "-z", "--", "."}

// spawnGit is runGit of git.ts for the read-only inventory queries; runGit records its answer. The repository config
// probe is left out: it only adds filter and lazy-fetch overrides, which neither `ls-files` nor `rev-parse` uses.
func spawnGit(directory string, args []string, limit int) gitResult {
	executable := system.GitExecutable(directory)
	if executable == "" {
		return gitResult{status: -1, err: &nodeError{code: "ENOENT", syscall: "spawn", path: "git"}, notFound: true}
	}
	arguments := []string{"--no-optional-locks", "-c", "core.fsmonitor=false"}
	if args[0] != "rev-parse" {
		arguments = append(arguments, "-c", "core.hooksPath="+hooksPath())
	}
	arguments = append(append(arguments, "-C", directory), args...)
	command := exec.Command(executable, arguments...)
	hideWindow(command)
	stdout := &cappedBuffer{limit: limit}
	stderr := &cappedBuffer{limit: limit}
	command.Stdout, command.Stderr = stdout, stderr
	err := command.Run()
	result := gitResult{status: -1, stdout: system.DecodeUTF8(stdout.Bytes()), stderr: system.DecodeUTF8(stderr.Bytes())}
	var exit *exec.ExitError
	switch {
	case stdout.overflow || stderr.overflow:
		result.err = &nodeError{code: "ENOBUFS", syscall: "spawnSync", path: executable}
	case err == nil || errors.As(err, &exit):
		result.status = command.ProcessState.ExitCode()
	default:
		result.err = newNodeError(err, "spawnSync", executable)
		result.notFound = errorCode(err) == "ENOENT"
	}
	return result
}

// explainFailure gives a failed listing the error Node reports. Node first reads the repository's own config to
// neutralize its filters, so a repository whose config Git cannot read fails with that refusal instead.
func explainFailure(directory string, result gitResult) gitResult {
	if result.status == 0 || result.notFound || result.err != nil || notARepository(result.stderr) {
		return result
	}
	// This second question is not recorded, so the failed check is not stored for replay (internal/replay).
	observed.Taint("a failed git listing was explained")
	executable := system.GitExecutable(directory)
	command := exec.Command(executable, "--no-optional-locks", "-c", "core.fsmonitor=false", "-c", "core.hooksPath="+hooksPath(),
		"-C", directory, "config", "--local", "--includes", "-z", "--list")
	command.Env = append(os.Environ(), "LC_ALL=C")
	hideWindow(command)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	err := command.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return result
	}
	status := command.ProcessState.ExitCode()
	message := strings.TrimSpace(system.DecodeUTF8(stderr.Bytes()))
	if status == 0 || status == 1 || (status == 128 && message == "fatal: --local can only be used inside a git repository") {
		return result
	}
	return gitResult{status: -1, err: errors.New("Could not inspect the repository's git filters. Check Git configuration and permissions: " + message)}
}

// cappedBuffer keeps at most limit bytes and drains the rest, so git never blocks on a full pipe.
type cappedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (buffer *cappedBuffer) Write(chunk []byte) (int, error) {
	if buffer.overflow || buffer.Len()+len(chunk) > buffer.limit {
		buffer.overflow = true
		return len(chunk), nil
	}
	return buffer.Buffer.Write(chunk)
}

var hooksPath = sync.OnceValue(func() string {
	executable, err := os.Executable()
	if err != nil {
		return os.Args[0]
	}
	return executable
})

// notARepository is /not a git repository/i.
func notARepository(stderr string) bool {
	return strings.Contains(asciiLower(stderr), "not a git repository")
}
