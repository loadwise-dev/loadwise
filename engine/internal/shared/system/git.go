// Port of lib/shared/system/git.ts.
package system

import "github.com/microsoft/typescript-go/loadwise/internal/rule"

// One synchronous way to run git. Callers keep their own limits and error wording; this module fixes the shared
// parts: UTF-8 text, a hidden Windows console, a clear signal when git is missing, the trusted executable, and the
// hardening that keeps an untrusted repository from starting programs.
//
// A Go engine process spawns no git. Everything in the TypeScript file below the result type (finding the trusted
// executable, probing the repository's filters, the hardening arguments, `gitBytes`, `gitOutputAsync`,
// `gitOutputOrThrow`, the orphan cleanup) exists only to start that process safely, so none of it is ported.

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

// RunGit runs git in `directory`.
// TODO(F-scan-program): a Go process has no git; the facts of each call (status, stdout, stderr, error) must come
// from Node in the scan request.
func RunGit(directory string, args []string, options ...GitRunOptions) GitResult {
	panic(rule.NotPorted("H-system", "RunGit"))
}
