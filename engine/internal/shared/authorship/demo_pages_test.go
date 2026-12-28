package authorship

import "testing"

func TestCodeMirrorDemoPage(t *testing.T) {
	const demo = "<title>CodeMirror: PEG.js Mode</title><link rel=stylesheet href=\"../../doc/docs.css\"><script src=\"../../lib/codemirror.js\"></script>"
	for _, example := range []struct{ name, file, text, want string }{
		{"demo of a mode", "assets/editors/codemirror/mode/pegjs/index.html", demo, "CodeMirror"},
		{"page of the team that uses the editor", "web/mode/ledger/index.html", "<title>Ledger mode</title><script src=\"../../lib/codemirror.js\"></script>", ""},
		{"demo title elsewhere", "web/editor.html", demo, ""},
	} {
		if got := copyOf(t, houseProject(example.file, example.text), example.file); got != example.want {
			t.Errorf("%s: copy of %q, want %q", example.name, got, example.want)
		}
	}
}
