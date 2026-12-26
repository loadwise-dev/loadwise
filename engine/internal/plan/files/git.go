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
	// unopened are the folders a successful listing left out because Git could not open them, relative to its folder.
	unopened []string
}

const (
	defaultGitBuffer = 1 << 20
	listingBuffer    = 128 << 20
)

// listingArguments is listWorkingTree's query: `-s -v` gives each tracked entry its mode and tags untracked ones `? `.
var listingArguments = []string{"ls-files", "-s", "-v", "--cached", "--others", "--exclude-standard", "-z", "--", "."}

// spawnGit is runGit of git.ts for the read-only inventory queries; runGit records its answer. The repository config
// probe is left out: it only adds filter and lazy-fetch overrides, which neither `ls-files` nor `rev-parse` uses.
// Git answers in English, because its warnings and refusals are read.
func spawnGit(directory string, args []string, limit int) gitResult {
	executable := system.GitExecutable(directory)
	if executable == "" {
		return gitResult{status: -1, err: &nodeError{code: "ENOENT", syscall: "spawn", path: "git"}, notFound: true}
	}
	command := system.GitInventoryCommand(executable, directory, hooksPath(), args, true)
	hideWindow(command)
	stdout := &cappedBuffer{limit: limit}
	stderr := &cappedBuffer{limit: limit}
	command.Stdout, command.Stderr = stdout, stderr
	err := system.RunInventoryCommand(command)
	result := gitResult{status: -1, stdout: system.DecodeUTF8(stdout.contents.Bytes()), stderr: system.DecodeUTF8(stderr.contents.Bytes())}
	var exit *exec.ExitError
	switch {
	case stdout.overflow || stderr.overflow:
		result.err = &nodeError{code: "ENOBUFS", syscall: "spawnSync", path: executable}
	case errors.Is(err, system.ErrGitTimeout):
		result.err = err
	case err == nil || errors.As(err, &exit):
		result.status = command.ProcessState.ExitCode()
		if result.status < 0 {
			result.err = system.StoppedGit(err)
		}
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
	if refusal := system.RepositoryRefusal(result.stderr); refusal != nil {
		return gitResult{status: -1, err: refusal}
	}
	// This second question is not recorded, so the failed check is not stored for replay (internal/replay).
	observed.Taint("a failed git listing was explained")
	executable := system.GitExecutable(directory)
	args := []string{"config", "--local", "--includes", "-z", "--list"}
	command := system.GitInventoryCommand(executable, directory, hooksPath(), args, true)
	hideWindow(command)
	var stderr bytes.Buffer
	command.Stderr = &stderr
	err := system.RunInventoryCommand(command)
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return result
	}
	status := command.ProcessState.ExitCode()
	message := strings.TrimSpace(system.DecodeUTF8(stderr.Bytes()))
	if status == 0 || status == 1 || (status == 128 && message == "fatal: --local can only be used inside a git repository") {
		return result
	}
	if tooLong := system.PathTooLongForGit(directory, message); tooLong != nil {
		return gitResult{status: -1, err: tooLong}
	}
	if refusal := system.RepositoryRefusal(message); refusal != nil {
		return gitResult{status: -1, err: refusal}
	}
	return gitResult{status: -1, err: errors.New("Could not inspect the repository's git filters. Check Git configuration and permissions: " + message)}
}

// cappedBuffer keeps at most limit bytes and drains the rest, so git never blocks on a full pipe. It does not
// embed its buffer: io.Copy would find the buffer's ReadFrom and go around Write, and the limit.
type cappedBuffer struct {
	contents bytes.Buffer
	limit    int
	overflow bool
}

func (buffer *cappedBuffer) Write(chunk []byte) (int, error) {
	if buffer.overflow || buffer.contents.Len()+len(chunk) > buffer.limit {
		buffer.overflow = true
		return len(chunk), nil
	}
	return buffer.contents.Write(chunk)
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
