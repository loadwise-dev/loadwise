package fixwrite

// Folder links are junctions on Windows, which Go's Lstat reports as irregular files and not as links. No write may
// follow one out of the project.

import (
	"os"
	"path/filepath"
	"testing"
)

// linkedProject is a project whose folder "link" leads to target, with access to it.
func linkedProject(t *testing.T, target func(root string) string) (root string, access *ProjectAccess) {
	t.Helper()
	root = realFolder(t)
	write(t, filepath.Join(root, "src", "a.ts"), "old")
	linkFolder(t, target(root), filepath.Join(root, "link"))
	access, err := NewProjectAccess([]string{root}, root)
	if err != nil {
		t.Fatal(err)
	}
	return root, access
}

func TestFolderLinkIsALink(t *testing.T) {
	root := realFolder(t)
	linkFolder(t, realFolder(t), filepath.Join(root, "link"))
	linkFolder(t, filepath.Join(root, "missing"), filepath.Join(root, "dangling"))
	write(t, filepath.Join(root, "a.ts"), "")
	for name, expected := range map[string]bool{"link": true, "dangling": true, "a.ts": false, ".": false, "none": false} {
		if found := isLink(filepath.Join(root, name)); found != expected {
			t.Errorf("%s: %v", name, found)
		}
	}
	requireFailure(t, writeResolvedFileAtomic(filepath.Join(root, "link"), "x", nil, nil), "Refusing to replace a symbolic link")
	requireFailure(t, writeResolvedFileAtomic(filepath.Join(root, "dangling"), "x", nil, nil), "Refusing to replace a symbolic link")
}

func TestLinkOutOfTheProjectIsRefused(t *testing.T) {
	outside := realFolder(t)
	write(t, filepath.Join(outside, "a.ts"), "old")
	root, access := linkedProject(t, func(string) string { return outside })
	for _, sample := range []Edit{
		{"link/a.ts", pointer("old"), pointer("new")},
		{"link/a.ts", pointer("old"), nil},
		{"link/new.ts", nil, pointer("new")},
		{"link/deep/new.ts", nil, pointer("new")},
	} {
		requireFailure(t, access.WriteFiles([]Edit{sample}, nil), "Refusing to access file outside project root")
		// A caller that skipped the containment check is stopped by the batch itself.
		direct := Edit{filepath.Join(root, sample.File), sample.Before, sample.After}
		requireFailure(t, WriteBatch([]Edit{direct}, BatchHooks{}), "File changed while applying fixes")
	}
	requireNames(t, outside, "a.ts")
	requireText(t, filepath.Join(outside, "a.ts"), "old")
}

func TestLinkInsideTheProjectWritesTheRealFile(t *testing.T) {
	root, access := linkedProject(t, func(root string) string { return filepath.Join(root, "src") })
	if err := access.WriteFiles([]Edit{{"link/a.ts", pointer("old"), pointer("new")}, {"link/b.ts", nil, pointer("b")}}, nil); err != nil {
		t.Fatal(err)
	}
	requireNames(t, filepath.Join(root, "src"), "a.ts", "b.ts")
	requireText(t, filepath.Join(root, "src", "a.ts"), "new")
	if !isLink(filepath.Join(root, "link")) {
		t.Error("the link was replaced")
	}
}

func TestDanglingFolderLink(t *testing.T) {
	outside := realFolder(t)
	missing := filepath.Join(outside, "missing")
	root, access := linkedProject(t, func(string) string { return missing })
	if real, err := RealTarget(filepath.Join(root, "link", "a.ts")); err != nil || real != filepath.Join(missing, "a.ts") {
		t.Errorf("resolved to %q, %v", real, err)
	}
	for _, file := range []string{"link", "link/a.ts", "link/deep/a.ts"} {
		requireFailure(t, access.WriteFiles([]Edit{{file, nil, pointer("x")}}, nil), "Refusing to access file outside project root")
		requireFailure(t, WriteBatch([]Edit{{filepath.Join(root, file), nil, pointer("x")}}, BatchHooks{}), "File changed while applying fixes")
	}
	requireNames(t, outside)

	inside, access := linkedProject(t, func(root string) string { return filepath.Join(root, "missing") })
	requireFailure(t, access.RequireFixable("link"), "Refusing to fix a dangling symbolic link: link")
	requireNames(t, inside, "link", "src")
}

// A parent folder is swapped for a link after everything was staged and checked.
func TestParentSwappedForALinkBeforeCommit(t *testing.T) {
	for name, edit := range map[string]Edit{
		"replace": {"src/a.ts", pointer("old"), pointer("new")},
		"remove":  {"src/a.ts", pointer("old"), nil},
		"create":  {"src/new.ts", nil, pointer("new")},
	} {
		for _, dangling := range []bool{false, true} {
			t.Run(name, func(t *testing.T) {
				outside, root := realFolder(t), realFolder(t)
				target := outside
				if dangling {
					target = filepath.Join(outside, "missing")
				} else {
					write(t, filepath.Join(outside, "a.ts"), "old")
				}
				before := names(t, outside)
				source := filepath.Join(root, "src")
				write(t, filepath.Join(source, "a.ts"), "old")
				swap := func() error {
					if err := os.Rename(source, source+"-moved"); err != nil {
						return err
					}
					linkFolder(t, target, source)
					return nil
				}
				resolved := Edit{filepath.Join(root, filepath.FromSlash(edit.File)), edit.Before, edit.After}
				requireFailure(t, WriteBatch([]Edit{resolved}, BatchHooks{BeforeWrite: swap}), "File changed while applying fixes")
				requireNames(t, outside, before...)
				if !dangling {
					requireText(t, filepath.Join(outside, "a.ts"), "old")
				}
				requireText(t, filepath.Join(source+"-moved", "a.ts"), "old")
			})
		}
	}
}
