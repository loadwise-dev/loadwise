package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
)

func TestReadFileOrFailureNamesTheFailure(t *testing.T) {
	directory := t.TempDir()
	file := filepath.Join(directory, "present.txt")
	if err := os.WriteFile(file, []byte("text"), 0o600); err != nil {
		t.Fatal(err)
	}
	fileSystem := newDiskScanFS()
	cases := []struct {
		path string
		text string
		code string
	}{
		{tspath.NormalizeSlashes(file), "text", ""},
		{tspath.NormalizeSlashes(filepath.Join(directory, "absent.txt")), "", rule.FailureNoEntry},
		{tspath.NormalizeSlashes(directory), "", rule.FailureIsDirectory},
	}
	for _, testCase := range cases {
		text, code := rule.ReadFileOrFailure(fileSystem, testCase.path)
		if text != testCase.text || code != testCase.code {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", testCase.path, text, code, testCase.text, testCase.code)
		}
	}
}
