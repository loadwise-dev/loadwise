package changes

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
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
	// NoticedRefs, when non-nil, suppresses duplicate no-merge-base stderr notices for the same ref.
	NoticedRefs map[string]bool
}

func failureReason(directory string, result system.GitResult) string {
	if result.NotFound {
		if _, err := os.Stat(directory); err == nil {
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
	reason := strings.TrimSpace(result.Stderr)
	if reason == "" {
		reason = "not a git repository?"
	}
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

// RunGit runs a git command with the repository hardening of system.RunGit and formats failures
// identically to lib/shared/changed-lines.ts runGit.
func RunGit(directory string, args []string, flag string) (string, error) {
	result := readGit(directory, args)
	if reason := failureReason(directory, result); reason != "" {
		return "", fmt.Errorf("%s could not read git changes: %s", flag, reason)
	}
	return result.Stdout, nil
}

// ValidatedRef validates a --changed-since ref argument identically to lib/shared/changed-lines.ts.
func ValidatedRef(since string) (string, error) {
	if since == "" || strings.HasPrefix(since, "-") {
		return "", errors.New(`--changed-since needs a git ref such as origin/main; refs starting with "-" are rejected.`)
	}
	return since, nil
}

// ComparisonBase resolves the merge base of ref and HEAD, matching lib/shared/changed-lines.ts.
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
			notice = TerminalSafe(fmt.Sprintf("%s: no merge base between %s and HEAD; comparing with %s itself.", flag, ref, ref))
		}
		return ref, notice, nil
	}
	reason := failureReason(directory, result)
	if reason == "" {
		reason = "no merge base found."
	}
	return "", "", fmt.Errorf("%s could not read git changes: %s", flag, reason)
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
	args = append(args, opts.Pathspecs...)

	diffText, err := RunGit(directory, args, flag)
	if err != nil {
		return Changes{}, notices, err
	}
	changes := ParseChangedRanges(diffText)
	if !opts.KeepUnchangedRenames {
		for _, file := range append([]string(nil), changes.Files...) {
			if len(changes.Ranges[file]) == 0 {
				changes.Delete(file)
			}
		}
	}
	if !sel.Staged {
		lsArgs := append([]string{"ls-files", "--others", "--exclude-standard", "-z", "--"}, opts.Pathspecs...)
		untracked, err := RunGit(directory, lsArgs, flag)
		if err != nil {
			return Changes{}, notices, err
		}
		for _, file := range strings.Split(untracked, "\x00") {
			if file != "" {
				setFile(&changes, file, WholeFile())
			}
		}
	}
	return changes, notices, nil
}

// TerminalSafe replaces control and bidi-control characters except \n, \t, and CRLF \r with U+FFFD,
// matching lib/shared/system/terminal-safe.ts.
func TerminalSafe(text string) string {
	var out strings.Builder
	out.Grow(len(text))
	for i := 0; i < len(text); {
		r, size := utf8.DecodeRuneInString(text[i:])
		if r == '\r' {
			if i+1 == len(text) || text[i+1] == '\n' {
				out.WriteByte('\r')
			} else {
				out.WriteRune(utf8.RuneError)
			}
			i += size
			continue
		}
		if r == '\n' || r == '\t' {
			out.WriteRune(r)
			i += size
			continue
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			out.WriteRune(utf8.RuneError)
			i += size
			continue
		}
		out.WriteString(text[i : i+size])
		i += size
	}
	return out.String()
}
