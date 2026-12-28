package plan

import "testing"

func TestCountPagesCountsWhatTheScanReadsAsPages(t *testing.T) {
	inventory := []string{"index.html", "docs/OLD.HTML", "docs/legacy.htm", "docs/html", "src/page.html.ts"}
	if pages := countPages(inventory); pages != 2 {
		t.Errorf("counted %d pages, want 2", pages)
	}
}
