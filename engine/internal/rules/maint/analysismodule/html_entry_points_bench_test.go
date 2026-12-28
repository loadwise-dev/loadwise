package analysismodule

import (
	"strings"
	"testing"
)

// A large page with thousands of tags: each is matched where it stands in the same text.
func BenchmarkHtmlScriptEntries(benchmark *testing.B) {
	page := "<!doctype html><body>" + strings.Repeat("<div class=\"row\"><span>é</span></div>\n", 2_000) +
		"<script src=\"./main.ts\"></script></body>"
	for range benchmark.N {
		if len(htmlScriptEntries(page)) != 1 {
			benchmark.Fatal("the entry was not found")
		}
	}
}
