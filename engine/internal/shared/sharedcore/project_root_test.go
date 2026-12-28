package sharedcore

import (
	"runtime"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestIsTempRootFoldsCaseOnWindows(t *testing.T) {
	temp := operatingSystemTemporaryDirectory()
	fs := vfstest.FromMap(map[string]string{}, runtime.GOOS != "windows")
	if !IsTempRoot(fs, temp) {
		t.Fatalf("expected IsTempRoot(%q) to be true", temp)
	}
	if runtime.GOOS != "windows" {
		return
	}
	otherCase := strings.ToLower(temp)
	if otherCase == temp {
		otherCase = strings.ToUpper(temp)
	}
	if !IsTempRoot(fs, otherCase) {
		t.Fatalf("expected IsTempRoot(%q) to match %q on Windows", otherCase, temp)
	}
}
