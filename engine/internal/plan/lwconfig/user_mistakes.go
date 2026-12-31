package lwconfig

import regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"

// userMistakes start the messages about what the user or the machine has to correct: each names the problem and what
// to do, so none asks for a crash report.
var userMistakes = regexp.MustCompile(`(?s)^(?:` +
	`Baseline not found: |Baseline file (?:contains invalid JSON|is nested too deeply to read): |Baseline must be \{ |The baseline path is a folder: |` +
	`Cannot (?:read|write) the baseline (?:at|to) |Cannot refresh the \w+ baseline because the scan skipped |` +
	`Another Loadwise operation is already in progress\.|` +
	`The Loadwise config path is a folder: |Circular config inheritance at |Config inheritance exceeds \d+ files at |` +
	`[^\n]*: duplicate inherited rule ID |` +
	`The path of this folder is too long for Git: |Git (?:refuses to|cannot) read this repository|` +
	// Without a word from Git the question itself failed: Git was stopped or answered too much.
	`Could not inspect the repository's git filters\. .*\b(?:fatal|error): |` +
	`--changed-since needs a git ref |` +
	`--(?:staged|changed-since) could not read git changes: (?:Git (?:cannot find|refuses to read|cannot read) |the current branch has no commit yet|git must be on PATH|directory not found: |` +
	`The path of this folder is too long for Git: |.*not a git repository|.*Fetch the ref and its history first ))`)

// IsUserMistake reports whether message is about a mistake of the user, not a fault of Loadwise.
func IsUserMistake(message string) bool { return userMistakes.MatchString(message) }
