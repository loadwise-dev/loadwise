package polyglot

import (
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// A stream that breaks off between two matches must not read as a complete list of them.
func TestReadMatchesReportsABrokenStream(t *testing.T) {
	broken := errors.New("pipe read failed")
	stream := io.MultiReader(strings.NewReader(`{"file":"a.java","ruleId":"example","range":{"start":{"line":0,"column":0}}}`+"\n"),
		iotest.ErrReader(broken))
	err := readMatches(stream, func(*match) error { return nil })
	if !errors.Is(err, broken) {
		t.Fatalf("readMatches = %v, want %v", err, broken)
	}
}
