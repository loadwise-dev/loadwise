package authorship

import "testing"

func TestExpectedOutput(t *testing.T) {
	const writer = "expect(html).toMatchFileSnapshot(`./${name.replace(/\\.[^/.]+$/, '')}_snapshots_${story}.html`)"
	const page = "<html><body><input></body></html>"
	for _, test := range []struct {
		name    string
		project map[string]string
		file    string
		want    bool
	}{
		{"name that a test above builds", map[string]string{"src/render.spec.ts": writer}, "src/cards/card.stories_snapshots_Full.html", true},
		{"only the word in the name", map[string]string{}, "src/cards/card.stories_snapshots_Full.html", false},
		{"test in another folder", map[string]string{"other/render.spec.ts": writer}, "src/cards/card.stories_snapshots_Full.html", false},
		{"page the test does not name", map[string]string{"src/render.spec.ts": writer}, "src/cards/snapshots.html", false},
		{"one fixed file", map[string]string{"src/render.test.ts": "toMatchFileSnapshot('./expected/list.html')"}, "src/expected/list.html", true},
		{"name too open to prove", map[string]string{"src/render.test.ts": "toMatchFileSnapshot(`./${name}.html`)"}, "src/index.html", false},
		{"snapshot folder", map[string]string{}, "src/__snapshots__/list.html", true},
		{"file snapshot folder", map[string]string{}, "src/__file_snapshots__/list.html", true},
		{"name that starts with a substitution", map[string]string{"src/render.test.ts": "toMatchFileSnapshot(`./${dir}/index.html`)"}, "src/cards/index.html", false},
		{"only the folder is fixed", map[string]string{"src/render.test.ts": "toMatchFileSnapshot(`./fixtures/${name}.html`)"}, "src/fixtures/card.html", false},
		{"name that people give a mail", map[string]string{"mail/payment.ts": ""}, "mail/payment.event.received.html", false},
	} {
		project := map[string]string{test.file: page}
		for name, text := range test.project {
			project[name] = text
		}
		if got := reasonFor(t, project, test.file) == expectedReason; got != test.want {
			t.Errorf("%s: hidden = %v, want %v", test.name, got, test.want)
		}
	}
}

func TestDocumentationPages(t *testing.T) {
	for _, test := range []struct {
		name, text string
		want       bool
	}{
		{"LuaDoc page", `<link rel="stylesheet" href="../luadoc.css"/><h1>LuaDoc</h1>`, true},
		{"stylesheet alone", `<link rel="stylesheet" href="luadoc.css"/><h1>Our guide</h1>`, false},
		{"YARD footer", `<div id="footer">Generated on Mon Jan 1 2024 by <a href="https://yardoc.org">yard</a></div>`, true},
		{"rustdoc page", `<meta name="generator" content="rustdoc">`, true},
	} {
		if got := reasonFor(t, map[string]string{"docs/a.html": test.text}, "docs/a.html") == generatorReason; got != test.want {
			t.Errorf("%s: hidden = %v, want %v", test.name, got, test.want)
		}
	}
}
