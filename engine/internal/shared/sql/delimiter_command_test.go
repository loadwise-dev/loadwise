package sql

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
)

func TestReadDelimiterCommandMatchesItsPattern(t *testing.T) {
	pattern := jsre.MustCompile(`^delimiter[ \t]+(\S+)[^\n]*`, "i")
	for _, text := range []string{
		"DELIMITER $$\nSELECT 1$$", "delimiter\t // rest ; here\r\n", "Delimiter ;", "delimiter", "delimiter\n;", "delimiter;",
		"delimiter \n$$", "delimiter  \u00a0x", "delimiter $$\u00a0y\nz", "delimiter \xff", "delimiters ;", "delimit",
	} {
		got, want := readDelimiterCommand(text, 0), pattern.Exec(text)
		if (got == nil) != (want == nil) {
			t.Errorf("%q: read %v, pattern %v", text, got, want)
		} else if got != nil && (got.delimiter != want.Groups[1] || got.end != len(want.Groups[0])) {
			t.Errorf("%q: read %+v, pattern %q", text, got, want.Groups)
		}
	}
}

func TestManyStatementsOnOneDelimiterLineAreSplitInTime(t *testing.T) {
	text := strings.Repeat("delimiter;", 100_000) + strings.Repeat("delimiter x;", 10)
	start := time.Now()
	if ranges := splitStatementRanges(text); len(ranges) < 100_000 {
		t.Errorf("%d statements", len(ranges))
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("took %v", elapsed)
	}
}
