package fixwrite

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/system"
)

func pointer(text string) *string { return &text }

func realFolder(t *testing.T) string {
	t.Helper()
	folder, err := RealTarget(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return folder
}

func write(t *testing.T, file, text string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	return file
}

func requireText(t *testing.T, file, expected string) {
	t.Helper()
	contents, err := os.ReadFile(file)
	if err != nil || string(contents) != expected {
		t.Errorf("%s: %q, %v; expected %q", filepath.Base(file), contents, err, expected)
	}
}

func names(t *testing.T, folder string) []string {
	t.Helper()
	entries, err := os.ReadDir(folder)
	if err != nil {
		t.Fatal(err)
	}
	found := []string{}
	for _, entry := range entries {
		found = append(found, entry.Name())
	}
	return found
}

func requireNames(t *testing.T, folder string, expected ...string) {
	t.Helper()
	if found := names(t, folder); !slices.Equal(found, expected) {
		t.Errorf("%s holds %q, expected %q", folder, found, expected)
	}
}

func requireFailure(t *testing.T, err error, part string) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), part) {
		t.Errorf("error %v, expected one with %q", err, part)
	}
}

// linkFolder makes a folder link: a junction on Windows, which needs no privilege.
func linkFolder(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		return
	}
	if output, err := exec.Command("cmd", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Skipf("no junction: %s", output)
	}
}

func deadProcess(t *testing.T) int {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^$")
	if err := command.Run(); err != nil {
		t.Fatal(err)
	}
	return command.Process.Pid
}

func owner(pid int) string { return strconv.Itoa(pid) + "-" + randomUUID() + ".lock" }

func claimPrefix(file string) string {
	key := sha256.Sum256([]byte(system.FileKey(file)))
	return filepath.Join(filepath.Dir(file), ".loadwise-"+hex.EncodeToString(key[:])+".reversal-")
}

func TestBatchWritesCreatesAndRemoves(t *testing.T) {
	root := realFolder(t)
	changed, removed := write(t, filepath.Join(root, "changed.ts"), "old\r\n"), write(t, filepath.Join(root, "removed.ts"), "gone")
	created := filepath.Join(root, "new", "nested", "created.ts")
	committed := false
	err := WriteBatch([]Edit{
		{changed, pointer("old\r\n"), pointer("new\r\n")}, {created, nil, pointer("text\n")}, {removed, pointer("gone"), nil},
	}, BatchHooks{OnCommit: func() error { committed = true; return nil }})
	if err != nil || !committed {
		t.Fatal(err, committed)
	}
	requireText(t, changed, "new\r\n")
	requireText(t, created, "text\n")
	requireNames(t, root, "changed.ts", "new")
	requireNames(t, filepath.Dir(created), "created.ts")
}

func TestFailedBatchLeavesNothingBehind(t *testing.T) {
	stop := errors.New("snapshot changed")
	cleanupErr := UsageError("receipt changed")
	for name, hooks := range map[string]BatchHooks{
		"before the first write": {BeforeWrite: func() error { return stop }},
		"after the last write":   {OnCommit: func() error { return stop }},
	} {
		t.Run(name, func(t *testing.T) {
			root := realFolder(t)
			kept, removed := write(t, filepath.Join(root, "kept.ts"), "old"), write(t, filepath.Join(root, "removed.ts"), "gone")
			hooks.OnRestored = func() error { return cleanupErr }
			err := WriteBatch([]Edit{
				{kept, pointer("old"), pointer("new")}, {filepath.Join(root, "a", "b", "c.ts"), nil, pointer("x")}, {removed, pointer("gone"), nil},
			}, hooks)
			var usage UsageError
			if !errors.Is(err, stop) || errors.As(err, &usage) {
				t.Errorf("rollback failure changed the original error classification: %v", err)
			}
			requireFailure(t, err, stop.Error())
			requireFailure(t, err, cleanupErr.Error())
			requireText(t, kept, "old")
			requireText(t, removed, "gone")
			requireNames(t, root, "kept.ts", "removed.ts")
		})
	}
}

func TestStaleTargetsStopTheBatch(t *testing.T) {
	root := realFolder(t)
	first, second := write(t, filepath.Join(root, "first.ts"), "one"), write(t, filepath.Join(root, "second.ts"), "two")
	first1 := Edit{first, pointer("one"), pointer("1")}
	// Two fixes that create the same file: the second finds it there and the first edit goes back.
	creation := Edit{filepath.Join(root, "created.ts"), nil, pointer("x")}
	requireFailure(t, WriteBatch([]Edit{first1, creation, creation}, BatchHooks{}), "File changed while applying fixes")
	requireFailure(t, WriteBatch([]Edit{first1, {second, pointer("other"), pointer("2")}}, BatchHooks{}), "File changed while applying fixes")
	requireFailure(t, WriteBatch([]Edit{first1, {second, pointer("two"), pointer("2")}}, BatchHooks{BeforeWrite: func() error {
		return os.WriteFile(second, []byte("owner edit"), 0o644)
	}}), "File changed while applying fixes")
	requireText(t, first, "one")
	requireText(t, second, "owner edit")
	if err := os.WriteFile(second, []byte{0x80}, 0o644); err != nil {
		t.Fatal(err)
	}
	requireFailure(t, WriteBatch([]Edit{first1, {second, pointer("\uFFFD"), pointer("2")}}, BatchHooks{}), "Invalid UTF-8 in fix target: "+second)
	requireNames(t, root, "first.ts", "second.ts")
	requireText(t, first, "one")
}

func TestHardLinkMadeWhileStagedIsRefused(t *testing.T) {
	root := realFolder(t)
	file := write(t, filepath.Join(root, "file.ts"), "old")
	alias := filepath.Join(root, "alias.ts")
	err := WriteBatch([]Edit{{file, pointer("old"), pointer("new")}}, BatchHooks{BeforeWrite: func() error { return os.Link(file, alias) }})
	var usage UsageError
	if !errors.As(err, &usage) {
		t.Errorf("%v", err)
	}
	requireFailure(t, err, "Refusing to replace a hard-linked file: "+file)
	requireText(t, alias, "old")
	requireNames(t, root, "alias.ts", "file.ts")
}

func TestReadOnlyTargetIsAUsageError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes read-only files")
	}
	root := realFolder(t)
	first, second := write(t, filepath.Join(root, "first.ts"), "old"), write(t, filepath.Join(root, "second.ts"), "old")
	if err := os.Chmod(second, 0o444); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(second, 0o644) })
	err := WriteBatch([]Edit{{first, pointer("old"), pointer("new")}, {second, pointer("old"), pointer("new")}}, BatchHooks{})
	if err != UsageError("Cannot write "+second+": it is read-only. No files changed.") {
		t.Errorf("%v", err)
	}
	requireText(t, first, "old")
	requireNames(t, root, "first.ts", "second.ts")
}

func TestModeSurvivesReplacementAndRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX permission bits")
	}
	root := realFolder(t)
	// Near the 255-byte name limit, so a temporary named after the target would be too long.
	script := write(t, filepath.Join(root, strings.Repeat("a", 240)+".ts"), "old")
	for _, fails := range []bool{true, false} {
		if err := os.Chmod(script, 0o775); err != nil {
			t.Fatal(err)
		}
		err := WriteBatch([]Edit{{script, pointer("old"), pointer("new")}}, BatchHooks{OnCommit: func() error {
			if fails {
				return errors.New("commit failed")
			}
			return nil
		}})
		if (err != nil) != fails {
			t.Fatal(err)
		}
		if info, _ := os.Stat(script); info.Mode().Perm() != 0o775 {
			t.Errorf("mode %v after a failure: %v", info.Mode(), fails)
		}
	}
}

func TestUnrestorableFileKeepsTheOwnersEditAndABackup(t *testing.T) {
	root := realFolder(t)
	file, other := write(t, filepath.Join(root, "file.ts"), "original"), write(t, filepath.Join(root, "other.ts"), "original")
	err := WriteBatch([]Edit{{file, pointer("original"), pointer("new")}, {other, pointer("original"), pointer("new")}}, BatchHooks{
		OnCommit: func() error {
			_ = os.WriteFile(file, []byte("owner edit"), 0o644)
			return errors.New("commit failed")
		},
	})
	var unrestored *UnrestoredError
	if !errors.As(err, &unrestored) || len(unrestored.Files) != 1 {
		t.Fatal(err)
	}
	requireText(t, file, "owner edit")
	requireText(t, other, "original")
	backups := slices.DeleteFunc(names(t, root), func(name string) bool { return !strings.HasSuffix(name, ".tmp") })
	if len(backups) != 1 {
		t.Fatal(backups)
	}
	backup := filepath.Join(root, backups[0])
	requireText(t, backup, "original")
	if err.Error() != "commit failed Review files that could not be restored: "+file+" (original saved at "+backup+")" {
		t.Error(err)
	}
}

// A folder can be swapped for a link after its path was checked. The text must not reach the outside.
func TestFolderSwappedForALinkIsRefused(t *testing.T) {
	root, outside := realFolder(t), realFolder(t)
	source := filepath.Join(root, "src")
	file := write(t, filepath.Join(source, "a.ts"), "old")
	write(t, filepath.Join(outside, "a.ts"), "old")
	err := WriteBatch([]Edit{{file, pointer("old"), pointer("new")}}, BatchHooks{BeforeWrite: func() error {
		if err := os.Rename(source, source+"-moved"); err != nil {
			return err
		}
		linkFolder(t, outside, source)
		return nil
	}})
	requireFailure(t, err, "File changed while applying fixes")
	requireText(t, filepath.Join(outside, "a.ts"), "old")
	requireNames(t, outside, "a.ts")
	requireText(t, filepath.Join(source+"-moved", "a.ts"), "old")
}

func TestStagedFileIsCheckedBeforeItReceivesText(t *testing.T) {
	root, outside := realFolder(t), realFolder(t)
	linkFolder(t, outside, filepath.Join(root, "link"))
	requireFailure(t, writeStagedFile(filepath.Join(root, "link", "a.tmp"), "secret", 0o600, nil), "File changed while applying fixes")
	if contents, err := os.ReadFile(filepath.Join(outside, "a.tmp")); err != nil || len(contents) != 0 {
		t.Errorf("%q %v", contents, err)
	}
}

func TestClaims(t *testing.T) {
	root := realFolder(t)
	file := write(t, filepath.Join(root, "target.ts"), "original")
	edit := []Edit{{file, pointer("original"), pointer("changed")}}
	requireBusy := func(claim string) {
		t.Helper()
		err := WriteBatch(edit, BatchHooks{})
		var busy *ClaimBusyError
		if !errors.As(err, &busy) || busy.Claim != claim {
			t.Errorf("%v, expected the claim %s", err, claim)
		}
		requireText(t, file, "original")
	}
	current := claimPrefix(file) + "active.lock"
	dead := deadProcess(t)

	if err := WithTargetClaim(file, func() error { requireBusy(current); return nil }); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"", "invalid", "0-" + randomUUID() + ".lock", owner(os.Getpid()), strings.Repeat("x", 65)} {
		write(t, current, name)
		requireBusy(current)
		requireText(t, current, name)
	}
	stale := owner(dead)
	write(t, current, stale)
	if err := os.Link(current, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	requireBusy(current)
	_ = os.Remove(filepath.Join(root, "alias"))

	// A collector of a dead claim can itself have died; a live or unclear one is left alone.
	recovery := filepath.Join(root, ".loadwise-recover-"+stale)
	for _, name := range []string{"", stale, owner(os.Getpid())} {
		write(t, recovery, name)
		requireBusy(recovery)
	}
	write(t, recovery, owner(dead))

	// Older versions named the process in the file name; its age does not matter.
	legacy := claimPrefix(file) + owner(os.Getpid())
	write(t, legacy, "")
	hourAgo := time.Now().Add(-time.Hour)
	_ = os.Chtimes(legacy, hourAgo, hourAgo)
	requireBusy(legacy)
	_ = os.Remove(legacy)
	write(t, claimPrefix(file)+owner(dead), "")

	if err := WriteBatch(edit, BatchHooks{}); err != nil {
		t.Fatal(err)
	}
	requireText(t, file, "changed")
	requireNames(t, root, "target.ts")
}

func TestHeldInterruptWaitsForTheOutermostRelease(t *testing.T) {
	original := exitProcess
	t.Cleanup(func() { exitProcess = original })
	var codes []int
	exitProcess = func(code int) { codes = append(codes, code) }
	root := realFolder(t)
	file := write(t, filepath.Join(root, "file.ts"), "old")
	release := HoldInterrupts()
	err := WriteBatch([]Edit{{file, pointer("old"), pointer("new")}}, BatchHooks{BeforeWrite: func() error {
		interrupts <- os.Interrupt
		return nil
	}})
	if err != nil || len(codes) != 0 {
		t.Fatal(err, codes)
	}
	requireText(t, file, "new")
	if !Interrupted() {
		t.Error("the waiting interrupt is not reported")
	}
	release()
	release()
	if !slices.Equal(codes, []int{130}) {
		t.Error(codes)
	}
}

func TestWaitForBatchesReturnsAfterTheLastHold(t *testing.T) {
	WaitForBatches()
	outer, inner := HoldInterrupts(), HoldInterrupts()
	waited := make(chan struct{})
	go func() {
		WaitForBatches()
		close(waited)
	}()
	inner()
	select {
	case <-waited:
		t.Fatal("returned while a write was under way")
	case <-time.After(50 * time.Millisecond):
	}
	outer()
	<-waited
}

func TestProjectAccess(t *testing.T) {
	root, outside, second := realFolder(t), realFolder(t), realFolder(t)
	write(t, filepath.Join(root, "src", "a.ts"), "a")
	write(t, filepath.Join(outside, "secret.ts"), "s")
	linkFolder(t, outside, filepath.Join(root, "linked"))
	linkFolder(t, filepath.Join(root, "src"), filepath.Join(root, "alias"))
	access, err := NewProjectAccess([]string{root, second}, filepath.Join(root, "src"))
	if err != nil {
		t.Fatal(err)
	}
	for file, expected := range map[string]string{
		filepath.Join(outside, "secret.ts"): "Refusing to access file outside project root",
		"../../escape.ts":                   "Refusing to access file outside project root",
		"..":                                "Refusing to access file outside project root",
		"../linked/secret.ts":               "Refusing to access file outside project root",
		"../linked/new/file.ts":             "Refusing to access file outside project root",
		"a\x00.ts":                          "Invalid file path outside project root",
	} {
		requireFailure(t, access.RequireFixable(file), expected)
		_, readErr := access.ReadFile(file)
		requireFailure(t, readErr, expected)
		requireFailure(t, access.WriteFiles([]Edit{{file, nil, pointer("x")}}, nil), expected)
	}
	requireNames(t, outside, "secret.ts")
	if text, err := access.ReadFile("../alias/a.ts"); err != nil || text != "a" {
		t.Error(text, err)
	}
	if err := access.WriteFiles([]Edit{{"../b/c.ts", nil, pointer("b")}, {filepath.Join(second, "d.ts"), nil, pointer("d")}}, nil); err != nil {
		t.Error(err)
	}
	requireText(t, filepath.Join(root, "b", "c.ts"), "b")
	requireText(t, filepath.Join(second, "d.ts"), "d")
	if _, err := access.ResolveDirectory(".."); err != nil {
		t.Error(err)
	}
	if err := os.Link(filepath.Join(root, "src", "a.ts"), filepath.Join(root, "src", "twin.ts")); err != nil {
		t.Fatal(err)
	}
	if err := access.RequireFixable("a.ts"); err != UsageError("Refusing to fix a hard-linked file: a.ts") {
		t.Error(err)
	}
}

func TestDanglingLinkIsRefused(t *testing.T) {
	root := realFolder(t)
	if err := os.Symlink(filepath.Join(root, "missing.ts"), filepath.Join(root, "alias.ts")); err != nil {
		t.Skip("symlinks need a privilege this run does not have")
	}
	access, err := NewProjectAccess([]string{root}, root)
	if err != nil {
		t.Fatal(err)
	}
	requireFailure(t, access.WriteFiles([]Edit{{"alias.ts", nil, pointer("x")}}, nil), "Refusing to fix a dangling symbolic link: alias.ts")
	requireNames(t, root, "alias.ts")
}

func TestByteOrderMarkIsWrittenBack(t *testing.T) {
	root := realFolder(t)
	marked := write(t, filepath.Join(root, "marked.ts"), ByteOrderMark+"old\n")
	access, err := NewProjectAccess([]string{root}, root)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := access.ReadFile("marked.ts"); err != nil || text != "old\n" {
		t.Fatal(text, err)
	}
	if err := access.WriteFiles([]Edit{{"marked.ts", pointer("old\n"), pointer("new\n")}, {"plain.ts", nil, pointer("x")}}, nil); err != nil {
		t.Fatal(err)
	}
	requireText(t, marked, ByteOrderMark+"new\n")
	requireText(t, filepath.Join(root, "plain.ts"), "x")
}

func TestBoundedText(t *testing.T) {
	root := realFolder(t)
	file, binary := write(t, filepath.Join(root, "a.ts"), "12345"), write(t, filepath.Join(root, "b.ts"), "\x80")
	for _, sample := range []struct {
		file  string
		limit int64
		ok    bool
	}{{file, 5, true}, {file, 4, false}, {binary, 5, false}} {
		if text, ok, err := ReadBoundedText(sample.file, sample.limit); err != nil || ok != sample.ok || ok && text != "12345" {
			t.Errorf("%+v: %q %v %v", sample, text, ok, err)
		}
	}
}
