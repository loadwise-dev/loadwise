package polyglot

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"

	"github.com/loadwise-dev/loadwise/engine/internal/observed"
)

// The functions below tell the check's record of what it read (internal/observed) about ast-grep, a child whose
// reads the engine does not see: a stored check result is replayed only while everything in the record is unchanged.

// start starts an ast-grep child and records the configuration it reads. A child that cannot start says nothing
// lasting about its input, so such a check is not stored.
func (s *scan) start(command *exec.Cmd) error {
	observed.Subtree(filepath.Dir(s.config))
	hideWindow(command)
	err := command.Start()
	if err != nil {
		observed.Taint("ast-grep did not start: " + err.Error())
	}
	return err
}

// finish waits for an ast-grep child. One that did not exit by itself, whatever its status, was stopped by something
// other than its input.
func finish(command *exec.Cmd) error {
	err := command.Wait()
	var exited *exec.ExitError
	if err != nil && (!errors.As(err, &exited) || exited.ExitCode() < 0) {
		observed.Taint("ast-grep did not run to its end: " + err.Error())
	}
	return err
}

// observeFiles records the files ast-grep is given to read, named from the scan's root.
func (s *scan) observeFiles(files []string) {
	if !observed.Active() {
		return
	}
	for _, file := range files {
		if !filepath.IsAbs(file) {
			file = filepath.Join(s.request.Root, file)
		}
		observed.Read(file)
	}
}

// observeDeadline keeps a check from being stored when a child ran into its time budget: a faster run of the same
// input would have finished.
func observeDeadline(ctx context.Context) {
	if ctx.Err() != nil {
		observed.Taint("ast-grep ran out of time")
	}
}
