package system

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

const (
	gitFatalStatus = 128
	gitUsageStatus = 129
	noLazyFetch    = "--no-lazy-fetch"
	probeTimeoutMs = 30_000
	revParse       = "rev-parse"
)

func repositoryQuery(args []string) bool {
	if len(args) == 0 || args[0] != revParse {
		return false
	}
	for index, arg := range args[1:] {
		if !strings.HasPrefix(arg, "-") && args[index] != "--git-path" {
			return false
		}
	}
	return true
}

// GitInventoryCommand prepares the file planner's read-only listing and config
// queries, for RunInventoryCommand. Object and working-tree queries need the full RunGit config probe.
func GitInventoryCommand(executable, directory, hooksPath string, args []string, probe bool) *exec.Cmd {
	command := exec.Command(executable, gitArguments(directory, hooksPath, args, nil, false)...)
	command.Env = gitEnvironment(directory, probe)
	command.WaitDelay = gitPipeGrace
	return command
}

func gitArguments(directory, hooksPath string, args, overrides []string, useCwd bool) []string {
	result := []string{"--no-optional-locks", "-c", "core.fsmonitor=false"}
	if len(args) == 0 || args[0] != revParse {
		result = append(result, "-c", "core.hooksPath="+hooksPath)
	}
	result = append(result, overrides...)
	if !useCwd {
		result = append(result, "-C", directory)
	}
	// Changed-line diffs supply -c pairs before their subcommand.
	for len(args) >= 2 && args[0] == "-c" {
		result = append(result, args[:2]...)
		args = args[2:]
	}
	if len(args) > 0 {
		switch args[0] {
		case "diff", "diff-files", "diff-index", "status":
			result = append(result, args[0], "--ignore-submodules=all")
			args = args[1:]
		}
	}
	return append(result, args...)
}

var falseSetting = regexp.MustCompile("(?i)^(false|no|off|0+)$")
var filterSetting = regexp.MustCompile(`(?s)^filter\.(.*)\.(clean|smudge|process|required)$`)
var remoteSetting = regexp.MustCompile(`(?s)^remote\..*\.(partialclonefilter|promisor)$`)

type gitConfig struct {
	worktree bool
	partial  bool
	filters  []string
}

func (settings *gitConfig) read(output string) {
	for entry := range strings.SplitSeq(output, "\x00") {
		key, value, _ := strings.Cut(entry, "\n")
		switch key {
		case "extensions.worktreeconfig":
			settings.worktree = !falseSetting.MatchString(value)
		case "extensions.partialclone":
			settings.partial = true
		default:
			if match := remoteSetting.FindStringSubmatch(key); match != nil && (match[1] == "partialclonefilter" || !falseSetting.MatchString(value)) {
				settings.partial = true
			}
			if match := filterSetting.FindStringSubmatch(key); match != nil {
				settings.filters = append(settings.filters, match[1])
			}
		}
	}
}

func (settings *gitConfig) overrides() ([]string, error) {
	var result []string
	if settings.partial {
		result = append(result, noLazyFetch)
	}
	seen := map[string]bool{}
	for _, name := range settings.filters {
		if seen[name] {
			continue
		}
		seen[name] = true
		if strings.ContainsAny(name, "=\n") {
			return nil, fmt.Errorf("The repository configures the git filter %q, whose name cannot be switched off, so git was not run.", name)
		}
		for _, suffix := range []string{"clean=", "smudge=", "process=", "required=false"} {
			result = append(result, "-c", "filter."+name+"."+suffix)
		}
	}
	return result, nil
}

func probeGit(executable, directory, hooksPath string, timeout *int) ([]string, error) {
	defaultTimeout := probeTimeoutMs
	if timeout == nil {
		timeout = &defaultTimeout
	}
	options := GitRunOptions{TimeoutMs: timeout}
	var settings gitConfig
	for _, scope := range []string{"--local", "--worktree"} {
		if scope == "--worktree" && !settings.worktree {
			break
		}
		args := gitArguments(directory, hooksPath, []string{"config", scope, "--includes", "-z", "--list"}, nil, false)
		run := spawnGit(executable, directory, args, options, true)
		if run.NotFound {
			return nil, run.Error
		}
		if run.Status != nil {
			switch *run.Status {
			case 0, 1:
				settings.read(run.Stdout)
				continue
			case gitFatalStatus:
				if scope == "--local" && strings.TrimSpace(run.Stderr) == "fatal: --local can only be used inside a git repository" {
					return nil, nil
				}
				if scope == "--worktree" && missingWorktreeConfig(directory, options) {
					return settings.overrides()
				}
			}
		}
		if errors.Is(run.Error, ErrGitTimeout) {
			return nil, run.Error
		}
		detail := cmp.Or(strings.TrimSpace(run.Stderr), run.SilentFailure())
		if run.Error != nil {
			detail = run.Error.Error()
		}
		if tooLong := PathTooLongForGit(directory, detail); tooLong != nil {
			return nil, tooLong
		}
		if refusal := RepositoryRefusal(detail); refusal != nil {
			return nil, refusal
		}
		return nil, fmt.Errorf("Could not inspect the repository's git filters. Check Git configuration and permissions: %s", detail)
	}
	return settings.overrides()
}

func missingWorktreeConfig(directory string, options GitRunOptions) bool {
	result := RunGit(directory, []string{revParse, "--absolute-git-dir"}, options)
	if !result.OK {
		return false
	}
	_, err := observed.Lstat(filepath.Join(trimLineEnding(result.Stdout), "config.worktree"))
	return errors.Is(err, os.ErrNotExist)
}
