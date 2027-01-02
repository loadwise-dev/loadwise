package changes

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/observed"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

const (
	maximumDiffBytes = 256 * 1024 * 1024
	gitTimeoutMs     = 60_000
	headRef          = "HEAD"
)

var missingHistoryPattern = regexp.MustCompile(`(?i)bad revision|unknown revision|not a valid object name|invalid object name|bad object|ambiguous argument|no merge base|shallow`)

const missingHistoryHint = "Fetch the ref and its history first (for example `git fetch origin main`); in GitHub Actions set `fetch-depth: 0` on actions/checkout."

// Selection describes which git diff to inspect.
type Selection struct {
	Staged bool
	Since  string
}

// ReadOptions limits the files inspected by ReadChangedRanges.
type ReadOptions struct {
	Pathspecs            []string
	KeepUnchangedRenames bool
	// When provided, match tracked destinations after Git has paired renames.
	// Pathspecs still limit untracked files.
	trackedFile func(string) bool
	// NoticedRefs, when non-nil, suppresses duplicate stderr notices for the same ref or unopened folder.
	NoticedRefs map[string]bool
}

func failureReason(directory string, result system.GitResult) string {
	if result.NotFound {
		if _, err := observed.Stat(directory); err == nil {
			return "git must be on PATH."
		}
		return "directory not found: " + directory
	}
	if result.Error != nil {
		return result.Error.Error()
	}
	if result.Status != nil && *result.Status == 0 {
		return ""
	}
	if silent := result.SilentFailure(); silent != "" {
		return silent + "."
	}
	reason := strings.TrimSpace(result.Stderr)
	if missingHistoryPattern.MatchString(reason) {
		return reason + " " + missingHistoryHint
	}
	return reason
}

func readGit(directory string, args []string) system.GitResult {
	defer scanservice.EnableGit()()
	maxBuf := maximumDiffBytes
	timeout := gitTimeoutMs
	return system.RunGit(directory, args, system.GitRunOptions{
		UseCwd:    true,
		MaxBuffer: &maxBuf,
		TimeoutMs: &timeout,
	})
}

// unresolved asks Git by exit status, since its messages follow the user's language.
func unresolved(directory, revision string) bool {
	result := readGit(directory, []string{"rev-parse", "--verify", "--quiet", revision})
	return result.Status != nil && *result.Status == 1
}

// branchWithoutCommit is why nothing can be compared before the first commit of a branch. HEAD alone still resolves
// where it names a commit the repository has lost, which is another problem.
func branchWithoutCommit(directory, flag string) error {
	if !unresolved(directory, headRef) {
		return nil
	}
	return errors.New(flag + " could not read git changes: the current branch has no commit yet. Make a first commit, " +
		"or check the staged files with --staged.")
}

// missingCommit is why a comparison with ref failed, when Git cannot find its commit or HEAD has none.
func missingCommit(directory, ref, flag string) error {
	if err := branchWithoutCommit(directory, flag); err != nil {
		return err
	}
	if !unresolved(directory, ref+"^{commit}") {
		return nil
	}
	return errors.New(flag + " could not read git changes: Git cannot find the commit or branch `" + ref + "`. Check the name, or " +
		"fetch it first (for example `git fetch origin main`); in GitHub Actions set `fetch-depth: 0` on actions/checkout.")
}

// RunGit runs a git command with the repository hardening of system.RunGit and names the
// flag that needed it in failures.
func RunGit(directory string, args []string, flag string) (string, error) {
	result := readGit(directory, args)
	if reason := failureReason(directory, result); reason != "" {
		return "", readFailure(flag, reason)
	}
	return result.Stdout, nil
}

func readFailure(flag, reason string) error {
	return fmt.Errorf("%s could not read git changes: %s", flag, reason)
}

// unopenedNotices name the folders Git could not open while it looked for new files, each once: a new file in one of
// them is a change nobody sees.
func unopenedNotices(directory, stderr string, noticed map[string]bool) []string {
	var notices []string
	for _, folder := range system.UnopenedDirectories(stderr, func() string {
		return readGit(directory, []string{"rev-parse", "--show-prefix"}).Stdout
	}) {
		folder = filepath.Join(directory, folder)
		if noticed[folder] {
			continue
		}
		if noticed != nil {
			noticed[folder] = true
		}
		notices = append(notices, system.TerminalSafe("Note: Git could not open "+folder+", so new files in it were not checked."))
	}
	return notices
}

// ValidatedRef validates a --changed-since ref argument. A leading dash would be read as a git option.
func ValidatedRef(since string) (string, error) {
	if since == "" || strings.HasPrefix(since, "-") {
		return "", errors.New(`--changed-since needs a git ref such as origin/main; refs starting with "-" are rejected.`)
	}
	return since, nil
}

// ComparisonBase resolves the merge base of ref and HEAD.
// It returns an optional stderr notice if ref and HEAD share no merge base.
func ComparisonBase(directory, ref, flag string, noticed map[string]bool) (string, string, error) {
	if ref == headRef {
		return headRef, "", nil
	}
	result := readGit(directory, []string{"merge-base", "--end-of-options", ref, "HEAD"})
	mergeBase := strings.TrimSpace(result.Stdout)
	if result.OK && mergeBase != "" {
		return mergeBase, "", nil
	}
	if result.Status != nil && *result.Status == 1 && strings.TrimSpace(result.Stderr) == "" {
		var notice string
		if noticed == nil || !noticed[ref] {
			if noticed != nil {
				noticed[ref] = true
			}
			notice = system.TerminalSafe(fmt.Sprintf("%s: no merge base between %s and HEAD; comparing with %s itself.", flag, ref, ref))
		}
		return ref, notice, nil
	}
	if missing := missingCommit(directory, ref, flag); missing != nil {
		return "", "", missing
	}
	reason := failureReason(directory, result)
	if reason == "" {
		reason = "no merge base found."
	}
	return "", "", readFailure(flag, reason)
}

// ReadChangedRanges returns changed new-side line ranges relative to directory, plus any stderr
// notices (for example a missing merge base).
func ReadChangedRanges(directory string, sel Selection, opts ReadOptions) (Changes, []string, error) {
	flag := "--changed-since"
	var target []string
	var notices []string
	if sel.Staged {
		flag = "--staged"
		target = []string{"--cached"}
	} else {
		ref, err := ValidatedRef(sel.Since)
		if err != nil {
			return Changes{}, nil, err
		}
		base, notice, err := ComparisonBase(directory, ref, flag, opts.NoticedRefs)
		if err != nil {
			return Changes{}, nil, err
		}
		if notice != "" {
			notices = append(notices, notice)
		}
		target = []string{"--end-of-options", base}
	}

	args := []string{
		"-c", "core.quotepath=false",
		"-c", "diff.noprefix=false",
		"-c", "diff.mnemonicPrefix=false",
		// A copy adds every line, while a move only changes the lines edited in transit.
		"-c", "diff.renames=true",
		"diff",
		"-U0",
		"--inter-hunk-context=0",
		"--no-color",
		"--no-ext-diff",
		"--no-textconv",
		"--src-prefix=a/",
		"--dst-prefix=b/",
		"--diff-filter=ACMRT",
		"--relative",
	}
	args = append(args, target...)
	args = append(args, "--")
	// Pathspecs hide rename candidates before Git matches them, including
	// competing destinations that would otherwise win an exact match.
	if opts.trackedFile != nil {
		args = append(args, ".")
	} else {
		args = append(args, opts.Pathspecs...)
	}

	diffText, err := RunGit(directory, args, flag)
	if err != nil {
		// HEAD is compared with unchecked, so only its diff finds out that there is no commit yet.
		if sel.Since == headRef {
			if withoutCommit := branchWithoutCommit(directory, flag); withoutCommit != nil {
				err = withoutCommit
			}
		}
		return Changes{}, notices, err
	}
	changes := ParseChangedRanges(diffText)
	changes.DeleteWhere(func(file string) bool {
		return (!opts.KeepUnchangedRenames && len(changes.Ranges[file]) == 0) ||
			(opts.trackedFile != nil && !opts.trackedFile(file))
	})
	if !sel.Staged {
		lsArgs := append([]string{"ls-files", "--others", "--exclude-standard", "-z", "--"}, opts.Pathspecs...)
		untracked := readGit(directory, lsArgs)
		if reason := failureReason(directory, untracked); reason != "" {
			return Changes{}, notices, readFailure(flag, reason)
		}
		notices = append(notices, unopenedNotices(directory, untracked.Stderr, opts.NoticedRefs)...)
		for _, file := range strings.Split(untracked.Stdout, "\x00") {
			if file != "" {
				setFile(&changes, file, WholeFile())
			}
		}
	}
	return changes, notices, nil
}
