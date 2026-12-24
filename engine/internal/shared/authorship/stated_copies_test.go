package authorship

import "testing"

func TestFilesThatTheProjectCallsCopies(t *testing.T) {
	const code = "var state = 1;\n"
	for _, test := range []struct {
		name, file, want string
		others           map[string]string
	}{
		{"named by the page beside it", "demo/serialize.js", statedCopyReason,
			map[string]string{"demo/step.html": "<!-- acorn.js, interpreter.js and serialize.js are copied from the\n    Interpreter project without modification. -->"}},
		{"named in the table of a readme", "template/exec.go", statedCopyReason,
			map[string]string{"template/README.md": "| `*.go` (`exec.go`, `funcs.go`) | verbatim from the standard library |"}},
		{"another file is the copy", "demo/page.js", "",
			map[string]string{"demo/step.html": "<!-- acorn.js is copied from the Interpreter project without modification. -->\n<script src=\"page.js\"></script>"}},
		{"path outside the project", "template/exec.go", statedCopyReason,
			map[string]string{"template/README.md": "| `exec.go` | verbatim from `$(go env GOROOT)/src/text/template/` |"}},
		{"named with a version", "demo/grid.js", statedCopyReason, map[string]string{"demo/README.md": "`grid.js` is an unmodified copy of jGrid 4.1."}},
		{"unchanged since an earlier step", "demo/server.js", "", map[string]string{"demo/README.md": "`server.js` is unchanged from the previous step. See https://docs.example."}},
		{"copied from an earlier step", "demo/server.js", "", map[string]string{"demo/README.md": "`server.js` is copied from chapter 2.1 without changes."}},
		{"changed after the copy", "demo/acorn.js", "",
			map[string]string{"demo/README.md": "acorn.js is copied from the Interpreter project. We changed the parser."}},
		{"marked by name", "web/lib/exif.js", linguistReason, map[string]string{".gitattributes": "/web/lib/exif.js linguist-vendored\n"}},
		{"in a marked folder of libraries", "libs/mount.js", linguistReason, map[string]string{".gitattributes": "libs/* linguist-vendored\n"}},
		{"language statistics", "web/app/cart.js", "", map[string]string{".gitattributes": "*.js linguist-vendored\nweb/** linguist-vendored\n"}},
		{"taken back", "libs/cart.js", "", map[string]string{".gitattributes": "libs/* linguist-vendored\nlibs/cart.js -linguist-vendored\n"}},
	} {
		project := houseProject(test.file, code)
		for name, text := range test.others {
			project[name] = text
		}
		if reason := reasonFor(t, project, test.file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestCopyOfAVendoredLibrary(t *testing.T) {
	const library = "/*\n Shiv v3.6.2 | @adamoss | MIT/GPL2 Licensed\n*/\nvar shiv = 1;\n"
	for _, test := range []struct{ name, first, second, want string }{
		{"library", library, library, twinCopyReason},
		{"changed library", library + "x();", library, ""},
		{"own code in both", "var cart = 1;\n", "var cart = 1;\n", ""},
	} {
		project := houseProject("web/shop/old.js", test.first)
		project["web/shop/vendor/old.js"] = test.second
		if reason := reasonFor(t, project, "web/shop/old.js"); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestNumberedSources(t *testing.T) {
	const joined = "// Input 0\nvar a = 1;\n// Input 1\nvar b = 1;\n// Input 2\nvar c = 1;\n"
	if reason := reasonFor(t, houseProject("web/main.js", joined), "web/main.js"); reason != bundleReason {
		t.Errorf("joined: got %q", reason)
	}
	if reason := reasonFor(t, houseProject("web/main.js", "// Input 0\nvar a = 1;\n"), "web/main.js"); reason != "" {
		t.Errorf("one comment: got %q", reason)
	}
}
