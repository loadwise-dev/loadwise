package model

import "github.com/loadwise-dev/loadwise/engine/internal/jskit"

// PathPredicate says whether a file is outside the scan: ignored by the project's ignore rules, or not one of the
// changed files.
type PathPredicate func(absolute string, subtree bool) bool

// TrackedDirectory is the canonical tracked parent of a checkout path: Missing for undefined (the parent is missing),
// Unverified for null (the parent could not be verified), otherwise Path.
type TrackedDirectory struct {
	Path       string
	Missing    bool
	Unverified bool
}

// ProjectFiles are the files of a project for the file checks.
type ProjectFiles struct {
	// Failure is why git did not run to its end, so that nothing is known about the files; nil otherwise.
	Failure error
	// Files are absolute paths.
	Files []string
	// Tracked says whether the files come from git.
	Tracked bool
	// TopLevelFiles are files directly in the git top-level above the project, where a monorepo keeps shared
	// configuration.
	TopLevelFiles []string
	// TrackedDirectories are the canonical tracked parents by checkout path; nil when undefined.
	TrackedDirectories *jskit.Map[string, TrackedDirectory]
	// UnverifiedTrackedFiles are eligible tracked files whose parent could not be verified inside the workspace.
	UnverifiedTrackedFiles []string
	// UnsafeTrackedDirectories: a worktree grep must not open unknown or out-of-scope tracked paths.
	UnsafeTrackedDirectories bool
	// TextFromIndex: a tracked file is marked assume-unchanged or skip-worktree, so a git search reads its text from
	// the index or not at all, whatever is on disk.
	TextFromIndex bool
	// Exclusions are git pathspecs for ignored folders, so a repository-wide search can skip them; nil when undefined.
	Exclusions *jskit.Set[string]
}
