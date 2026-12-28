package authorship

import (
	"strings"
	"testing"
)

func TestPagesThatABuildFileConcatenates(t *testing.T) {
	const source = "<html>\n<head><title>Board editor</title></head>\n<body>\n<div id=\"toolbar\" class=\"top\"></div>\n<div id=\"workspace\" class=\"main\"></div>\n<p>Drag a block to the workspace.</p>\n<p>Press the run button to start.</p>\n<iframe src=\"help.html\" class=\"side\"></iframe>\n</body>\n</html>\n"
	built := source + "<script>OFFLINE = true;</script>\n"
	makefile := "offline:\n\techo > ui/offline.html\n\tcat ui/index.html >> ui/offline.html\n"
	for _, test := range []struct {
		name, build, command, page string
		want                       string
	}{
		{"Makefile", "Makefile", makefile, built, concatenatedReason},
		{"workflow", ".github/workflows/offline.yml", "    run: cat ${{ github.workspace }}/ui/index.html >> ${{ github.workspace }}/ui/offline.html\n", built, concatenatedReason},
		{"shell script beside the pages", "ui/build.sh", "cat index.html extra.js > offline.html\n", built, concatenatedReason},
		{"page written by hand since", "Makefile", makefile, strings.Repeat("<p>Another page altogether, written by hand.</p>\n", 5), ""},
		{"only shown", "Makefile", "show:\n\tcat ui/index.html\n\techo > ui/offline.html\n", built, ""},
		{"command switched off", "Makefile", "offline:\n\t# cat ui/index.html > ui/offline.html\n", built, ""},
		{"page and its backup", "Makefile", "save:\n\tcat ui/index.html > ui/offline.html\nrestore:\n\tcat ui/offline.html > ui/index.html\n", built, ""},
		{"written outside the project", "Makefile", "offline:\n\tcat ui/index.html > /ui/offline.html\n", built, ""},
		{"filtered copy of other lines", "Makefile", "offline:\n\tcat ui/index.html | wc -l > ui/offline.html\n", built, ""},
		{"made from data only", "Makefile", "offline:\n\tcat ui/data.json > ui/offline.html\n", built, ""},
	} {
		files := map[string]string{"ui/index.html": source, "ui/offline.html": test.page, test.build: test.command}
		if reason := reasonFor(t, files, "ui/offline.html"); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
		if reason := reasonFor(t, files, "ui/index.html"); reason != "" {
			t.Errorf("%s: the source page got %q", test.name, reason)
		}
	}
}

func TestPageConvertedFromCodeSamples(t *testing.T) {
	const markdown = "# Обход границ\n\n```js\n// Подключаем модули, чтобы показать диалог\napp.device.sendCommands(lowerBounds);\n```\n"
	const page = "<html><body>\n<h1 id=\"%D0%BE%D0%B1%D1%85%D0%BE%D0%B4-%D0%B3%D1%80%D0%B0%D0%BD%D0%B8%D1%86\">Обход границ</h1>\n<pre><code><span>// Подключаем модули, чтобы показать диалог</span>\napp.device.sendCommands(lowerBounds);\n</code></pre>\n</body></html>\n"
	for _, test := range []struct{ name, page, want string }{
		{"code repeated", page, convertedReason},
		{"code run by a demo", "<html><body>\n<h1 id=\"обход-границ\">Обход границ</h1>\n<script>\n// Подключаем модули, чтобы показать диалог\napp.device.sendCommands(lowerBounds);\n</script>\n</body></html>\n", ""},
		{"code changed", strings.Replace(page, "lowerBounds", "upperBounds", 1), ""},
	} {
		files := map[string]string{"help/bounds.md": markdown, "help/bounds.html": test.page}
		if reason := reasonFor(t, files, "help/bounds.html"); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}
