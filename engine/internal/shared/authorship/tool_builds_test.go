package authorship

import (
	"strings"
	"testing"
)

const unmarkedPage = "<!doctype html><html><body><img src=\"a.png\"></body></html>"

func TestToolBuildsAndCapturedInput(t *testing.T) {
	const iconfont = `<title>IconFont Demo</title><h1><a href="https://www.iconfont.cn/" title="iconfont" target="_blank">x</a></h1>`
	const saved = "<!DOCTYPE html>\n<!-- saved from url=(0029)https://files.example.net/get -->\n<html></html>"
	const instaSnapshot = "---\nsource: crates/lint/tests/spec_tests.rs\nexpression: case.js\n---\n# Input\n"
	const mail = `<div class="mj-column-per-100 mj-outlook-group-fix"></div>`
	minified := "export const run=[" + strings.Repeat("(a)=>load(a),", 60) + "]\n"
	longData := "export const icons=[" + strings.Repeat("'M12 2 2 7l10 5 10-5-10-5z',", 40) + "]\n"
	for _, test := range []struct {
		name, file string
		files      map[string]string
		want       string
	}{
		{"Flutter web build", "web/index.html", map[string]string{"web/index.html": unmarkedPage, "web/main.dart.js": "x", "web/flutter_service_worker.js": "x"}, flutterReason},
		{"Flutter source page", "web/index.html", map[string]string{"web/index.html": unmarkedPage}, ""},
		{"plain Dart beside a written page", "web/index.html", map[string]string{"web/index.html": unmarkedPage, "web/main.dart.js": "x"}, ""},
		{"snapshot input", "specs/case.js", map[string]string{"specs/case.js": ownCode, "specs/case.js.snap": instaSnapshot}, snapshotInputReason},
		{"prettier snapshot input", "specs/case.js", map[string]string{"specs/case.js": ownCode, "specs/case.js.prettier-snap": "x"}, snapshotInputReason},
		{"snapshot of something else", "src/case.js", map[string]string{"src/case.js": ownCode, "src/case.js.snap": "---\nsource: src/lib.rs\nexpression: total\n---\n"}, ""},
		{"saved page in docs", "docs/pages/get.html", map[string]string{"docs/pages/get.html": saved}, savedPageReason},
		{"saved page in a published docs site", "docs/get.html", map[string]string{"docs/get.html": saved, "docs/index.html": unmarkedPage}, ""},
		{"saved page that is served", "public/terms.html", map[string]string{"public/terms.html": saved}, ""},
		{"written page in docs", "docs/guide.html", map[string]string{"docs/guide.html": unmarkedPage}, ""},
		{"icon font demo", "static/font/demo_index.html", map[string]string{"static/font/demo_index.html": iconfont}, generatorReason},
		{"page that links iconfont", "static/about.html", map[string]string{"static/about.html": `<title>About</title><a href="https://www.iconfont.cn/" title="iconfont">icons</a>`}, ""},
		{"compiled mail beside its template", "emails/reset.html", map[string]string{"emails/reset.html": mail, "emails/reset.mjml": "<mjml/>"}, generatorReason},
		{"mail markup without a template beside it", "emails/reset.html", map[string]string{"emails/reset.html": mail, "emails/other.mjml": "<mjml/>"}, ""},
		{"minified bundle", "ui/dist/app_Ab3-x9.js", map[string]string{"ui/dist/app_Ab3-x9.js": minified}, minifiedReason},
		{"script in a build folder", "build/release.js", map[string]string{"build/release.js": ownCode}, ""},
		{"long data in a build folder", "build/icons.js", map[string]string{"build/icons.js": longData}, ""},
		{"written script with a packed line", "build/release.js", map[string]string{"build/release.js": strings.Repeat(ownCode, 1+len(minified)/(2*len(ownCode))) + minified}, ""},
		{"long line outside a build folder", "src/app.js", map[string]string{"src/app.js": minified}, ""},
	} {
		if reason := reasonFor(t, test.files, test.file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}
