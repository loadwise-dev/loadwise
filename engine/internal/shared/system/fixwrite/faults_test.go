package fixwrite

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

const created = "export const created = 1;\n"

// boundedAttempts are the first attempt and its retries.
var boundedAttempts = 1 + len(retryDelays)

var errDisk = errors.New("disk failure")

func onSystem(windows, other syscall.Errno) error {
	if runtime.GOOS == "windows" {
		return windows
	}
	return other
}

// errBusy is what the system answers while another program has the file open, errDenied when it does not allow a step.
var (
	errBusy   = onSystem(32, syscall.EBUSY)
	errDenied = onSystem(5, syscall.EPERM)
)

// replaceStep puts a test's version in the place of a file step until the test ends.
func replaceStep[Step any](t *testing.T, step *Step, replacement func(original Step) Step) {
	original := *step
	t.Cleanup(func() { *step = original })
	*step = replacement(original)
}

func failRenames(t *testing.T) {
	replaceStep(t, &Rename, func(func(string, string) error) func(string, string) error {
		return func(string, string) error { return errDisk }
	})
}

func failLinks(t *testing.T, failure error) {
	replaceStep(t, &linkFile, func(func(string, string) error) func(string, string) error {
		return func(string, string) error { return failure }
	})
}

// failRemovals fails the first removals of a matching file and counts every attempt on one.
func failRemovals(t *testing.T, failure error, failures int, matches func(string) bool) *int {
	attempts := 0
	replaceStep(t, &removeFile, func(remove func(string) error) func(string) error {
		return func(file string) error {
			if matches(file) {
				if attempts++; attempts <= failures {
					return failure
				}
			}
			return remove(file)
		}
	})
	return &attempts
}

func isStagedName(file string) bool { return strings.HasSuffix(file, ".tmp") }

func TestNewFileIsCopiedOnlyWhereLinksAreUnavailable(t *testing.T) {
	for name, sample := range map[string]struct {
		failure error
		written bool
	}{
		"links are not allowed": {errDenied, true},
		"another failure":       {errDisk, false},
	} {
		t.Run(name, func(t *testing.T) {
			root := realFolder(t)
			failLinks(t, sample.failure)
			err := WriteBatch([]Edit{{filepath.Join(root, "new", "created.ts"), nil, pointer(created)}}, BatchHooks{})
			if sample.written {
				if err != nil {
					t.Fatal(err)
				}
				requireText(t, filepath.Join(root, "new", "created.ts"), created)
				requireNames(t, filepath.Join(root, "new"), "created.ts")
				return
			}
			if !errors.Is(err, errDisk) {
				t.Error(err)
			}
			requireNames(t, root)
		})
	}
}

func TestFileThatAppearsBeforePublicationStays(t *testing.T) {
	for name, linked := range map[string]bool{"linked": true, "copied": false} {
		t.Run(name, func(t *testing.T) {
			root := realFolder(t)
			file := filepath.Join(root, "created.ts")
			replaceStep(t, &linkFile, func(link func(string, string) error) func(string, string) error {
				return func(from, to string) error {
					write(t, to, "kept text")
					if !linked {
						return errDenied
					}
					return link(from, to)
				}
			})
			if err := WriteBatch([]Edit{{file, nil, pointer(created)}}, BatchHooks{}); !errors.Is(err, os.ErrExist) {
				t.Error(err)
			}
			requireText(t, file, "kept text")
			requireNames(t, root, "created.ts")
		})
	}
}

func TestLaterFailureUndoesCreationsAndRemovals(t *testing.T) {
	for name, linksFail := range map[string]bool{"linked": false, "copied": true} {
		t.Run(name, func(t *testing.T) {
			root := realFolder(t)
			removed, edited := write(t, filepath.Join(root, "removed.ts"), created), write(t, filepath.Join(root, "edited.ts"), "before")
			if linksFail {
				failLinks(t, errDenied)
			}
			failRenames(t)
			err := WriteBatch([]Edit{
				{filepath.Join(root, "created.ts"), nil, pointer(created)}, {removed, pointer(created), nil}, {edited, pointer("before"), pointer("after")},
			}, BatchHooks{})
			if !errors.Is(err, errDisk) {
				t.Error(err)
			}
			requireText(t, removed, created)
			requireText(t, edited, "before")
			requireNames(t, root, "edited.ts", "removed.ts")
			if identity, err := identityOfPath(removed); err != nil || identity.links != 1 {
				t.Errorf("%+v %v", identity, err)
			}
		})
	}
}

func TestRemovalKeepsAnEditMadeWhileStaged(t *testing.T) {
	root := realFolder(t)
	file := write(t, filepath.Join(root, "generated.ts"), created)
	err := WriteBatch([]Edit{{file, pointer(created), nil}}, BatchHooks{BeforeWrite: func() error {
		write(t, file, "owner edit")
		return nil
	}})
	requireFailure(t, err, "File changed while applying fixes")
	requireText(t, file, "owner edit")
	requireNames(t, root, "generated.ts")
}

// Another program, such as a virus scanner, can hold a file for a moment.
func TestRemovalsOfNewFilesAreRetried(t *testing.T) {
	for name, failure := range map[string]error{"busy": errBusy, "denied": errDenied} {
		t.Run("the staged name, "+name, func(t *testing.T) {
			root := realFolder(t)
			file := filepath.Join(root, "created.ts")
			attempts := failRemovals(t, failure, 2, isStagedName)
			if err := WriteBatch([]Edit{{file, nil, pointer(created)}}, BatchHooks{}); err != nil {
				t.Fatal(err)
			}
			requireText(t, file, created)
			requireNames(t, root, "created.ts")
			// The cleanup at the end finds the staged name gone.
			if *attempts != 4 {
				t.Errorf("%d attempts", *attempts)
			}
		})
		t.Run("the new file in a rollback, "+name, func(t *testing.T) {
			root := realFolder(t)
			file, existing := filepath.Join(root, "created.ts"), write(t, filepath.Join(root, "existing.ts"), "before")
			failRenames(t)
			attempts := failRemovals(t, failure, 2, func(removed string) bool { return removed == file })
			err := WriteBatch([]Edit{{file, nil, pointer(created)}, {existing, pointer("before"), pointer("after")}}, BatchHooks{})
			if err != errDisk || *attempts != 3 {
				t.Errorf("%v after %d attempts", err, *attempts)
			}
			requireNames(t, root, "existing.ts")
		})
	}
}

func TestStagedNameThatStaysRollsTheNewFileBack(t *testing.T) {
	root := realFolder(t)
	attempts := failRemovals(t, errBusy, boundedAttempts, isStagedName)
	if err := WriteBatch([]Edit{{filepath.Join(root, "created.ts"), nil, pointer(created)}}, BatchHooks{}); !errors.Is(err, errBusy) {
		t.Error(err)
	}
	if *attempts != boundedAttempts+1 {
		t.Errorf("%d attempts", *attempts)
	}
	requireNames(t, root)
}

func TestNewFileThatCannotBeRemovedIsReported(t *testing.T) {
	root := realFolder(t)
	file := filepath.Join(root, "created.ts")
	failRemovals(t, errBusy, 1000, func(removed string) bool { return isStagedName(removed) || removed == file })
	err := WriteBatch([]Edit{{file, nil, pointer(created)}}, BatchHooks{})
	if err == nil || err.Error() != errBusy.Error()+" Review files that could not be restored: "+file {
		t.Error(err)
	}
	requireText(t, file, created)
	if found := names(t, root); len(found) != 2 {
		t.Errorf("only the two blocked names should remain: %q", found)
	}
}

func TestRollbackKeepsAnEditOfTheNewFile(t *testing.T) {
	root := realFolder(t)
	file, existing := filepath.Join(root, "created.ts"), write(t, filepath.Join(root, "existing.ts"), "before")
	failRenames(t)
	attempts := 0
	replaceStep(t, &removeFile, func(remove func(string) error) func(string) error {
		return func(removed string) error {
			if removed != file {
				return remove(removed)
			}
			attempts++
			write(t, file, "editor text")
			return errBusy
		}
	})
	err := WriteBatch([]Edit{{file, nil, pointer(created)}, {existing, pointer("before"), pointer("after")}}, BatchHooks{})
	if err == nil || err.Error() != "disk failure Review files that could not be restored: "+file || attempts != 1 {
		t.Errorf("%v after %d attempts", err, attempts)
	}
	requireText(t, file, "editor text")
}

func TestReplacementWaitsForABusyFile(t *testing.T) {
	for name, saved := range map[string]bool{"unchanged": false, "saved meanwhile": true} {
		t.Run(name, func(t *testing.T) {
			root := realFolder(t)
			first, second := write(t, filepath.Join(root, "first.ts"), "old"), write(t, filepath.Join(root, "second.ts"), "old")
			attempts := 0
			replaceStep(t, &Rename, func(rename func(string, string) error) func(string, string) error {
				return func(from, to string) error {
					if to == second {
						if attempts++; attempts == 1 {
							if saved {
								write(t, second, "editor save")
							}
							return errBusy
						}
					}
					return rename(from, to)
				}
			})
			err := WriteBatch([]Edit{{first, pointer("old"), pointer("new")}, {second, pointer("old"), pointer("new")}}, BatchHooks{})
			if saved {
				requireFailure(t, err, "File changed while applying fixes: "+second)
				requireText(t, first, "old")
				requireText(t, second, "editor save")
			} else {
				if err != nil || attempts != 2 {
					t.Errorf("%v after %d attempts", err, attempts)
				}
				requireText(t, first, "new")
				requireText(t, second, "new")
			}
			requireNames(t, root, "first.ts", "second.ts")
		})
	}
}

func TestRollbackKeepsAnEditMadeWhileTheFileIsBusy(t *testing.T) {
	root := realFolder(t)
	file := write(t, filepath.Join(root, "existing.ts"), "original")
	attempts := 0
	replaceStep(t, &Rename, func(rename func(string, string) error) func(string, string) error {
		return func(from, to string) error {
			if attempts++; attempts == 2 {
				write(t, file, "editor save")
				return errBusy
			}
			return rename(from, to)
		}
	})
	err := WriteBatch([]Edit{{file, pointer("original"), pointer("fixed")}}, BatchHooks{OnCommit: func() error { return errDisk }})
	var unrestored *UnrestoredError
	if !errors.As(err, &unrestored) || !errors.Is(err, errDisk) || attempts != 2 {
		t.Errorf("%v after %d attempts", err, attempts)
	}
	requireText(t, file, "editor save")
	backups := slices.DeleteFunc(names(t, root), func(name string) bool { return name == "existing.ts" })
	if len(backups) != 1 || !isStagedName(backups[0]) {
		t.Fatal(backups)
	}
	requireText(t, filepath.Join(root, backups[0]), "original")
}

// The backup holds the text of a file that may be private, so it is created private.
func TestBackupIsPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX permission bits")
	}
	root := realFolder(t)
	file := write(t, filepath.Join(root, "removed.ts"), created)
	err := WriteBatch([]Edit{{file, pointer(created), nil}}, BatchHooks{BeforeWrite: func() error {
		for _, name := range names(t, root) {
			if info, err := os.Stat(filepath.Join(root, name)); isStagedName(name) && (err != nil || info.Mode().Perm() != ownerOnly) {
				t.Errorf("%s: %v %v", name, info.Mode(), err)
			}
		}
		return nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	requireNames(t, root)
}

// Several runs can find the same abandoned claim at once. Only one at a time may go on.
func TestAbandonedClaimHasOneSuccessor(t *testing.T) {
	root := realFolder(t)
	claim := filepath.Join(root, "run.reversal-active.lock")
	dead := deadProcess(t)
	for range 20 {
		write(t, claim, owner(dead))
		var inside, entered atomic.Int32
		var contenders sync.WaitGroup
		for range 8 {
			contenders.Go(func() {
				err := WithReversalLock(root, "run", func() error {
					if inside.Add(1) != 1 {
						t.Error("two runs hold the claim")
					}
					entered.Add(1)
					time.Sleep(time.Millisecond)
					inside.Add(-1)
					return nil
				})
				var busy *ClaimBusyError
				if err != nil && !errors.As(err, &busy) {
					t.Error(err)
				}
			})
		}
		contenders.Wait()
		if entered.Load() == 0 {
			// Each saw another at work: the claim is free or abandoned still, so the next run gets it.
			if err := WithReversalLock(root, "run", func() error { return nil }); err != nil {
				t.Error(err)
			}
		}
		requireNames(t, root)
	}
}

// A batch holds interrupts by itself: the process ends only once every file is in place.
func TestInterruptedBatchIsFinishedFirst(t *testing.T) {
	root := realFolder(t)
	first, second := write(t, filepath.Join(root, "first.ts"), "old"), write(t, filepath.Join(root, "second.ts"), "old")
	original := exitProcess
	t.Cleanup(func() { exitProcess = original })
	exited := 0
	exitProcess = func(int) {
		exited++
		requireText(t, first, "new")
		requireText(t, second, "new")
		requireNames(t, root, "first.ts", "second.ts")
	}
	err := WriteBatch([]Edit{{first, pointer("old"), pointer("new")}, {second, pointer("old"), pointer("new")}}, BatchHooks{BeforeWrite: func() error {
		interrupts <- os.Interrupt
		return nil
	}})
	if err != nil || exited != 1 {
		t.Errorf("%v, exited %d times", err, exited)
	}
}
