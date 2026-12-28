package coreautofocustemplate

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestEmbeddedDataDoesNotMakeAPageMinified(t *testing.T) {
	long := strings.Repeat("A", minifiedLineLength+1)
	const missingAlt = "\n<img src=\"cover.png\">"
	const file = "/app/page.html"
	for label, source := range map[string]string{
		"font in a style":          "<style>@font-face{src:url(data:font/woff2;base64," + long + ")}</style>",
		"unquoted apostrophe":      "<p title=it's>a</p><STYLE>a{b:url(" + long + ")}</Style >",
		"end tag in a longer name": "<style>/*</styles>" + long + "*/</style>",
		"comment":                  "<!-- " + long + " -->",
		"body over several lines":  "<style data-a='>'>\n" + long + "\n</style>",
	} {
		source += missingAlt
		result := analyzeTemplateFile(vfstest.FromMap(map[string]string{file: source}, true), file, source, nil)
		if result.skipReason != "" || len(result.findings) != 1 || result.findings[0].Line() != 1+strings.Count(source, "\n") {
			t.Errorf("%s: got %d findings, skip %q", label, len(result.findings), result.skipReason)
		}
	}
}

func TestLongMarkupStaysMinified(t *testing.T) {
	markup := strings.Repeat("<span></span>", 450)
	long := strings.Repeat("A", minifiedLineLength+1)
	for label, source := range map[string]string{
		"elements":                    markup,
		"long prose":                  "<p>" + long + "</p>",
		"after a script":              "<script>a</script>" + markup,
		"after a comment":             "<!---->" + markup,
		"around a script":             markup[:len(markup)/2] + "<script>a</script>" + markup[len(markup)/2:],
		"inline bundle":               "<script>var x=[" + long + "];</script>",
		"style named in a script":     "<script>'<style>" + long + "</style>'</script>",
		"unclosed style":              "<style>" + long,
		"unclosed comment":            "<!-- " + long,
		"unclosed value":              `<a title="` + long,
		"script named in a value":     `<a title="<script>">` + markup + "</a><script></script>",
		"comment opened in a value":   `<a title="<!--">` + markup + "</a><!-- -->",
		"element named like a script": "<scripts>" + long + "</scripts>",
	} {
		if !hasMinifiedLine(source) {
			t.Errorf("%s should stay minified", label)
		}
	}
}
