package authorship

import regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"

// CodeMirror ships demo pages beside its modes, an index.html or one per dialect. Such a page carries no banner, but its
// title and the paths into the release are its own.
var codeMirrorDemo = &product{name: "CodeMirror", keys: []string{"codemirror"},
	path: pattern(`(?:^|/)mode/[\w-]+/[\w-]+\.html$`),
	body: regexp.MustCompile(`<title>CodeMirror: [\s\S]*\.\./\.\./doc/docs\.css[\s\S]*\.\./\.\./lib/codemirror\.js`)}

func demoPageProduct(file, text string) *product {
	if codeMirrorDemo.path.MatchString(file) && codeMirrorDemo.body.MatchString(text) {
		return codeMirrorDemo
	}
	return nil
}
