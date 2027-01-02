// Git for the inventory commands. Kept in step with lib/shared/system/git.ts, which the Node API and the GitHub Action
// use.
package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/nativepath"
)

// GitRunOptions is GitRunOptions of git.ts. Pointer fields are `undefined` when nil.
type GitRunOptions struct {
	// TimeoutMs kills git after this long. Nil keeps Node's default of no timeout.
	TimeoutMs *int
	// MaxBuffer is the largest stdout or stderr accepted. Nil keeps Node's default of 1 MiB.
	MaxBuffer *int
	// Input is the text written to git's stdin.
	Input *string
	// UseCwd starts git in `directory` instead of passing `-C directory`. A missing directory then fails the spawn
	// itself with ENOENT, which reads as git missing, where `-C` lets git report it.
	UseCwd bool
}

// GitResult is the outcome of one git run.
type GitResult struct {
	// OK: git ran and exited with status 0.
	OK bool
	// Status is the exit status, or nil (`null`) when git could not start, timed out or overflowed its buffer.
	Status *int
	Stdout string
	Stderr string
	// Error is why git did not run to completion: the spawn, timeout or buffer error. Nil is `undefined`.
	Error error
	// NotFound: the spawn failed with ENOENT: git is not on PATH (or, with `UseCwd`, the directory is missing).
	NotFound bool
}

const defaultGitBuffer = 1 << 20
const gitPipeGrace = time.Second

// realpath is fs.realpathSync.native. filepath.EvalSymlinks does not follow Windows junctions, so it would trust an
// executable that a junction places inside the project. Tests stand in for links they cannot create.
var realpath = nativepath.Realpath

// Scans alternate between the repository root and individual workspaces.
const maxGitLookupDirectories = 32

var gitLookup struct {
	sync.Mutex
	recording   observed.RecordingID
	cwd         string
	searchPath  string
	byDirectory map[string]string
}

// GitExecutable is the git to start in directory, "" when there is none. It never comes from the project's folders or
// from the package binaries npm and npx put on PATH; an in-project PATH entry is only a Windows fallback.
func GitExecutable(directory string) string {
	cwd, err := os.Getwd()
	if err != nil {
		return ""
	}
	searchPath, ok := os.LookupEnv("PATH")
	if !ok && runtime.GOOS != "windows" {
		searchPath = "/usr/bin:/bin"
	}
	gitLookup.Lock()
	defer gitLookup.Unlock()
	recording := observed.CurrentRecording()
	if gitLookup.cwd != cwd || gitLookup.searchPath != searchPath || gitLookup.recording != recording {
		gitLookup.recording = recording
		gitLookup.cwd, gitLookup.searchPath = cwd, searchPath
		gitLookup.byDirectory = make(map[string]string)
	}
	if executable := gitLookup.byDirectory[directory]; executable != "" {
		return executable
	}
	executable := findGit(directory, cwd, searchPath)
	if executable != "" {
		if len(gitLookup.byDirectory) >= maxGitLookupDirectories {
			clear(gitLookup.byDirectory)
		}
		gitLookup.byDirectory[directory] = executable
	}
	return executable
}

func findGit(directory, cwd, searchPath string) string {
	roots := []string{}
	for _, root := range []string{cwd, directory} {
		absolute, err := filepath.Abs(root)
		if err != nil {
			return ""
		}
		if runtime.GOOS != "windows" && absolute == "/" {
			continue
		}
		roots = append(roots, FileKey(absolute))
		if real, err := observed.Realpath(absolute); err == nil {
			roots = append(roots, FileKey(real))
		}
	}
	inside := func(candidate string) bool {
		for _, root := range roots {
			if IsPathInsideOrEqual(root, candidate) {
				return true
			}
		}
		return false
	}
	filename := "git"
	if runtime.GOOS == "windows" {
		filename = "git.exe"
	}
	fallback := ""
	// A Windows PATH entry can be searchable without allowing a listing of
	// its ancestors. Repeat negative probes by exact path on replay.
	var missing []string
	recordMisses := runtime.GOOS == "windows" && observed.Active()
	if recordMisses {
		defer func() {
			if len(missing) != 0 {
				observed.Asked(observed.MissingGitRunner, "", missing, "", observed.Answer{})
			}
		}()
	}
	for _, entry := range filepath.SplitList(searchPath) {
		if runtime.GOOS == "windows" {
			entry = strings.TrimSpace(entry)
			if len(entry) >= 2 && entry[0] == '"' && entry[len(entry)-1] == '"' {
				entry = entry[1 : len(entry)-1]
			}
		}
		if !filepath.IsAbs(entry) {
			continue
		}
		candidate := filepath.Join(entry, filename)
		real, err := realpath(candidate)
		if recordMisses && errors.Is(err, os.ErrNotExist) {
			missing = append(missing, candidate)
			continue
		}
		observed.Looked(candidate, err)
		if err != nil {
			if recordMisses {
				observed.Taint("Git executable lookup failed for " + candidate)
			}
			continue
		}
		key, resolved := FileKey(candidate), FileKey(real)
		if packageBinary(key) || packageBinary(resolved) {
			continue
		}
		info, err := observed.Stat(real)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		if runtime.GOOS != "windows" {
			if _, err := observed.LookPath(real); err != nil {
				continue
			}
		}
		if !inside(key) && !inside(resolved) {
			return real
		}
		if runtime.GOOS == "windows" && fallback == "" && key == resolved {
			fallback = real
		}
	}
	return fallback
}

func packageBinary(name string) bool {
	return strings.Contains(strings.ReplaceAll(name, "\\", "/"), "/node_modules/")
}

// gitOutput does not embed its buffer: io.Copy would find the buffer's ReadFrom and go around Write, and the limit.
type gitOutput struct {
	contents bytes.Buffer
	limit    int
	cancel   context.CancelFunc
	overflow bool
}

func (output *gitOutput) Write(chunk []byte) (int, error) {
	if len(chunk) > output.limit-output.contents.Len() {
		output.overflow = true
		output.cancel()
		return 0, ErrGitOutputLimit
	}
	return output.contents.Write(chunk)
}

// hooksOwnGitDirectory says whether GIT_DIR is the one git exports to the hooks of the linked worktree around
// directory. Git finds it without the variable, and with it takes the folder it starts in for the top of the
// worktree, so that a hook in a project's subfolder would read no staged change.
func hooksOwnGitDirectory(directory string) bool {
	gitDirectory := os.Getenv("GIT_DIR")
	if gitDirectory == "" || os.Getenv("GIT_WORK_TREE") != "" {
		return false
	}
	marker, err := observed.ReadFile(filepath.Join(gitDirectory, "gitdir"))
	if err != nil {
		return false
	}
	gitFile := strings.TrimSpace(string(marker))
	// `worktree.useRelativePaths` writes the path relative to the folder that holds it.
	if !filepath.IsAbs(gitFile) {
		gitFile = filepath.Join(gitDirectory, gitFile)
	}
	worktree, err := observed.Realpath(filepath.Dir(gitFile))
	if err != nil {
		return false
	}
	real, err := observed.Realpath(directory)
	return err == nil && IsPathInsideOrEqual(FileKey(worktree), FileKey(real))
}

func gitEnvironment(directory string, probe bool) []string {
	environment := []string{}
	ownGitDirectory := hooksOwnGitDirectory(directory)
	ChildEnvironment(nil).Each(func(name, value string) {
		// GIT_DIFF_OPTS overrides -U0, which would count unchanged context as editable lines.
		if strings.EqualFold(name, "GIT_DIFF_OPTS") {
			return
		}
		if probe && strings.EqualFold(name, "LC_ALL") || ownGitDirectory && strings.EqualFold(name, "GIT_DIR") {
			return
		}
		environment = append(environment, name+"="+value)
	})
	if probe {
		environment = append(environment, "LC_ALL=C")
	}
	return environment
}
func spawnGit(executable, directory string, args []string, options GitRunOptions, probe bool) GitResult {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var timeout time.Duration
	if options.TimeoutMs != nil && *options.TimeoutMs > 0 {
		timeout = time.Duration(*options.TimeoutMs) * time.Millisecond
		timed, stop := context.WithTimeout(ctx, timeout)
		defer stop()
		ctx = timed
	}
	limit := defaultGitBuffer
	if options.MaxBuffer != nil && *options.MaxBuffer > 0 {
		limit = *options.MaxBuffer
	}
	stdout := &gitOutput{limit: limit, cancel: cancel}
	stderr := &gitOutput{limit: limit, cancel: cancel}
	command := exec.CommandContext(ctx, executable, args...)
	command.WaitDelay = gitPipeGrace
	command.Env = gitEnvironment(directory, probe)
	command.Stdout, command.Stderr = stdout, stderr
	if options.UseCwd {
		command.Dir = directory
	}
	if options.Input != nil {
		command.Stdin = strings.NewReader(*options.Input)
	}
	HideWindow(command)
	started := time.Now()
	err := command.Run()
	result := GitResult{Stdout: DecodeUTF8(stdout.contents.Bytes()), Stderr: DecodeUTF8(stderr.contents.Bytes())}
	var exit *exec.ExitError
	switch {
	case stdout.overflow || stderr.overflow:
		result.Error = ErrGitOutputLimit
	case ctx.Err() != nil && err != nil:
		result.Error = unfinishedGitError(ctx, err, timeout)
	case err == nil || errors.As(err, &exit):
		status := command.ProcessState.ExitCode()
		if status < 0 {
			result.Error = StoppedGit(err)
			break
		}
		result.Status = &status
		result.OK = status == 0
	case options.UseCwd && workingDirectoryTooLong(err, directory):
		result.Error = pathTooLongForGit(directory)
	default:
		result.Error = unfinishedGitError(ctx, err, timeout)
		result.NotFound = errors.Is(err, os.ErrNotExist)
	}
	if result.Error != nil && command.Process != nil {
		cleanupGit(command, started)
	}
	return result
}

// StoppedGit is the error of a git that something ended before it answered, such as a signal. It has said nothing about
// the repository.
func StoppedGit(err error) error {
	return fmt.Errorf("git was stopped before it finished (%w)", err)
}

// RunInventoryCommand runs a GitInventoryCommand. A git that ended but left its output open is a timeout, noted for
// the check as RunGit's are: the file planner reads a failed query as "Git cannot list this", which would otherwise
// leave files out of a scan that reports itself complete.
func RunInventoryCommand(command *exec.Cmd) error {
	started := time.Now()
	err := command.Run()
	if !errors.Is(err, exec.ErrWaitDelay) {
		return err
	}
	timedOut := unfinishedGitError(context.Background(), err, 0)
	noteGitTimeout(timedOut)
	cleanupGit(command, started)
	return timedOut
}

// SilentFailure is the reason for a git that ended with an error status and no message, "" for any other result. Git
// itself always names the problem, except where it was asked to be quiet.
func (result GitResult) SilentFailure() string {
	if result.Status == nil {
		return ""
	}
	return SilentFailure(*result.Status, result.Stderr)
}

// SilentFailure is GitResult.SilentFailure for an exit status and what git printed.
func SilentFailure(status int, stderr string) string {
	if status == 0 || strings.TrimSpace(stderr) != "" {
		return ""
	}
	return "git stopped with exit code " + strconv.Itoa(status)
}

// runGit handles the read-only inventory queries of the files and maint scans; RunGit records its answer.
func runGit(directory string, args []string, options ...GitRunOptions) GitResult {
	scanservice.RequireGit()
	var settings GitRunOptions
	if len(options) > 0 {
		settings = options[0]
	}
	executable := GitExecutable(directory)
	if executable == "" {
		return missingGit()
	}
	hooksPath, err := os.Executable()
	if err != nil {
		return GitResult{Error: err}
	}
	var overrides []string
	if !repositoryQuery(args) {
		overrides, err = probeGit(executable, directory, hooksPath, settings.TimeoutMs)
		if err != nil {
			return probeFailure(err, directory, settings.UseCwd)
		}
	}
	arguments := gitArguments(directory, hooksPath, args, overrides, settings.UseCwd)
	result := spawnGit(executable, directory, arguments, settings, mayWarnOfDirectories(args))
	if len(overrides) > 0 && overrides[0] == noLazyFetch && result.Status != nil && *result.Status == gitUsageStatus && strings.Contains(result.Stderr, noLazyFetch) {
		return GitResult{Error: errors.New("The repository is a partial clone and this git is too old to switch lazy fetching off (it needs git 2.45 or later), so git was not run.")}
	}
	return refused(result)
}

// probeFailure answers a failed probe: a missing working directory reads as git being missing.
func probeFailure(err error, directory string, useCwd bool) GitResult {
	if useCwd {
		if _, statErr := observed.Stat(directory); errors.Is(statErr, os.ErrNotExist) {
			return missingGit()
		}
	}
	return GitResult{Error: err, NotFound: errors.Is(err, os.ErrNotExist)}
}

func missingGit() GitResult {
	return GitResult{Error: &nodeError{code: "ENOENT", message: "spawn git ENOENT"}, NotFound: true}
}
