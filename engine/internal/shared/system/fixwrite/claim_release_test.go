package fixwrite

import (
	"errors"
	iofs "io/fs"
	"os"
	"path/filepath"
	"testing"
)

const claimName = "owner.lock"

func TestClaimingInAMissingFolderReportsItAsMissing(t *testing.T) {
	missing := filepath.Join(realFolder(t), "missing")
	err := WithFileClaim(missing, claimName, func() error {
		t.Error("ran without a claim")
		return nil
	})
	if !errors.Is(err, iofs.ErrNotExist) {
		t.Errorf("got %v", err)
	}
}

func TestAFailedClaimWriteLeavesNoOwnerBehind(t *testing.T) {
	root := realFolder(t)
	t.Run("failing", func(t *testing.T) {
		replaceStep(t, &writeClaimText, func(func(*os.File, string) (int, error)) func(*os.File, string) (int, error) {
			return func(*os.File, string) (int, error) { return 0, errDisk }
		})
		if err := WithFileClaim(root, claimName, func() error { return nil }); !errors.Is(err, errDisk) {
			t.Errorf("got %v", err)
		}
	})
	entered := false
	if err := WithFileClaim(root, claimName, func() error { entered = true; return nil }); err != nil || !entered {
		t.Errorf("the next run was blocked: %v", err)
	}
	requireNames(t, root)
}

func TestReleaseKeepsAClaimThatTookItsPlace(t *testing.T) {
	root := realFolder(t)
	claim := filepath.Join(root, claimName)
	err := WithFileClaim(root, claimName, func() error {
		if err := os.Rename(claim, filepath.Join(root, "moved")); err != nil {
			return err
		}
		write(t, claim, "other owner")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	requireText(t, claim, "other owner")
}
