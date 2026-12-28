package secmisc

import (
	"strings"
	"testing"
	"time"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

func TestUnitTextReadsJavaScriptOffsets(t *testing.T) {
	for _, text := range []string{"", "abc", "aé😀b\nc", "😀😀", "\xffa😀"} {
		source := NewUnitText(text)
		length := jskit.Length(text)
		if source.Length() != length {
			t.Errorf("%q: Length %d, want %d", text, source.Length(), length)
		}
		units := 0
		for index, character := range text {
			if got := source.ByteOffset(units); got != index {
				t.Errorf("%q: ByteOffset(%d) = %d, want %d", text, units, got, index)
			}
			if got := source.UnitOffset(0, index); got != units {
				t.Errorf("%q: UnitOffset(0, %d) = %d, want %d", text, index, got, units)
			}
			if got, want := source.Slice(units, length), text[index:]; got != want {
				t.Errorf("%q: Slice(%d) = %q, want %q", text, units, got, want)
			}
			units++
			if character > 0xFFFF {
				units++
			}
		}
		if source.Slice(length, length+5) != "" || source.Slice(0, length+5) != text || source.Slice(2, 1) != "" {
			t.Errorf("%q: a slice past the end or backwards is not clamped", text)
		}
	}
}

// One script of many commands and a file of many scripts each took time quadratic in their size.
func TestShellInjectionsOfLargeScripts(t *testing.T) {
	const scriptCount = 40_000
	line := "a"
	text := strings.Repeat(line+"\n", scriptCount)
	scripts := make([]*yamlkit.Scalar, 0, scriptCount+1)
	for index := range scriptCount {
		script := yamlkit.NewScalar(line)
		script.Range, script.HasRange = [3]int{2 * index, 2*index + 1, 2*index + 1}, true
		scripts = append(scripts, script)
	}
	sinks := strings.Repeat("eval x;", 60_000) + `eval "$BRANCH"`
	last := yamlkit.NewScalar(sinks)
	last.Range, last.HasRange = [3]int{len(text), len(text) + len(sinks), len(text) + len(sinks)}, true
	text += sinks
	scripts = append(scripts, last)

	var offsets []int
	start := time.Now()
	ReportShellInjectionsIn(scripts, NewUnitText(text), jsre.MustCompile(`\$(BRANCH)\b`, "g"), "rule", func(_ string, offset int, _ string) {
		offsets = append(offsets, offset)
	})
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Errorf("the scripts took %v", elapsed)
	}
	if want := len(text) - len(`$BRANCH"`); len(offsets) != 1 || offsets[0] != want {
		t.Errorf("reported at %v, want [%d]", offsets, want)
	}
}
