package relmisc

import (
	"strings"
	"testing"
)

func TestCompactInlineImagesKeepsSmallSource(t *testing.T) {
	source := "<img src=\"data:image/png;base64,AAAA\">\nlet é = 1;\n"
	result, ok := CompactInlineImages(strings.NewReader(source), len(source), 1<<20)
	if !ok || string(result) != source {
		t.Fatalf("got %q, %v", result, ok)
	}
}

func TestCompactInlineImagesShortensLongPayload(t *testing.T) {
	prefix := `src="data:image/png;base64,`
	source := prefix + strings.Repeat("A", 200*1024) + "\"\nend\n"
	result, ok := CompactInlineImages(strings.NewReader(source), len(source), 100*1024)
	if !ok {
		t.Fatal("expected a compacted source")
	}
	if len(result) >= len(source) || !strings.HasSuffix(string(result), "\nend\n") {
		t.Fatalf("unexpected length %d", len(result))
	}
}

func TestCompactInlineImagesRejectsOverLimit(t *testing.T) {
	source := strings.Repeat("x", 100) + "\n"
	if _, ok := CompactInlineImages(strings.NewReader(source), len(source), 10); ok {
		t.Fatal("expected undefined")
	}
}
