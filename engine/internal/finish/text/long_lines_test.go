package text

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestDiffLinesCutLongLinesAroundTheChange(t *testing.T) {
	filler := strings.Repeat("é", 100_000)
	before := "const text = '" + filler + "'; await one(); const rest = '" + filler + "';"
	after := strings.Replace(before, "await one();", "await Promise.all(all);", 1)
	lines := DiffLines(before, after)
	if len(lines) != 2 || !strings.Contains(lines[0], "await one();") || !strings.Contains(lines[1], "await Promise.all(all);") {
		t.Fatalf("the change is not shown: %.400q", lines)
	}
	for _, line := range lines {
		if len(line) > maxSourceLine+20 || !utf8.ValidString(line) || !strings.HasPrefix(line[6:], "...") || !strings.HasSuffix(line, "...") {
			t.Errorf("%d bytes: %.400q", len(line), line)
		}
	}
}

func TestDiffLinesKeepLinesOfOrdinaryLength(t *testing.T) {
	line := strings.Repeat("a", maxSourceLine-1)
	lines := DiffLines(line+"b", line+"c")
	if lines[0] != "    - "+line+"b" || lines[1] != "    + "+line+"c" {
		t.Errorf("%q", lines)
	}
}

func TestDiffLinesCutUnchangedLongLinesFromTheStart(t *testing.T) {
	long := "first " + strings.Repeat("a", 1000)
	lines := DiffLines(long+"\none", long+"\ntwo")
	if !strings.HasPrefix(lines[0], "      first aaa") || len(lines[0]) > maxSourceLine+20 {
		t.Errorf("%q", lines)
	}
}
