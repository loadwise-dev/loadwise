package authorship

import (
	"strings"
	"testing"
)

const (
	pageSkeleton = "<!doctype html>\n<html>\n<head>\n<meta charset=\"utf-8\">\n<title>$$$TITLE$$$</title>\n<link rel=\"stylesheet\" href=\"static/style.css\">\n</head>\n<body>\n<img src=\"static/menu.svg\">\n$$$MAIN$$$\n</body>\n</html>\n"
	docsScript   = "import os\nfrom lib.writer import render\nrender(os.path.join(root, 'docs'), os.path.join(root, 'docs', 'source'))\n"
	docsModule   = "def render(target, source):\n    shutil.copy(os.path.join(source, 'Template.html'), target)\n"
)

func TestPagesRenderedByAScript(t *testing.T) {
	rendered := strings.NewReplacer("$$$TITLE$$$", "Camera", "$$$MAIN$$$", "<p>A camera.</p>").Replace(pageSkeleton)
	literalPage := strings.Replace(rendered, "static/menu.svg", "menu.svg", 1)
	literalSkeleton := strings.NewReplacer("static/menu.svg", "menu.svg", "$$$TITLE$$$", "%s", "$$$MAIN$$$", "%s").Replace(pageSkeleton)
	literalScript := "PAGE = Path('app') / 'docs' / 'api.html'\nTEMPLATE = \"\"\"" + literalSkeleton + "\"\"\"\nPAGE.write_text(TEMPLATE % (title, body))\n"
	docs := func(extra map[string]string) map[string]string {
		files := map[string]string{
			"package.json": `{"scripts":{"docs":"python tools/docs.py"}}`, "tools/docs.py": docsScript, "tools/lib/writer.py": docsModule,
			"docs/source/Template.html": pageSkeleton, "docs/Camera.html": rendered,
		}
		for name, text := range extra {
			files[name] = text
		}
		return files
	}
	for _, test := range []struct {
		name, file string
		files      map[string]string
		want       string
	}{
		{"template file", "docs/Camera.html", docs(nil), renderedReason},
		{"template literal and a Makefile", "server/app/docs/api.html", map[string]string{"Makefile": "docs:\n\tpython app/docs.py\n", "server/app/docs.py": literalScript, "server/app/docs/api.html": literalPage}, renderedReason},
		{"edited page", "docs/Camera.html", docs(map[string]string{"docs/Camera.html": strings.Replace(rendered, "static/menu.svg", "static/logo.svg", 1)}), ""},
		{"script that no command runs", "docs/Camera.html", docs(map[string]string{"package.json": `{"scripts":{"build":"tsc"}}`}), ""},
		{"script that writes nothing", "docs/Camera.html", docs(map[string]string{"tools/lib/writer.py": "def render(target, source):\n    check(os.path.join(source, 'Template.html'))\n"}), ""},
		{"page in another folder", "site/Camera.html", docs(map[string]string{"site/Camera.html": rendered}), ""},
		{"template without placeholders", "docs/Camera.html", docs(map[string]string{"docs/source/Template.html": rendered}), ""},
	} {
		if reason := reasonFor(t, test.files, test.file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}

func TestFoldersThatAnUpstreamNoteLists(t *testing.T) {
	const note = "# Skills (upstream)\n\nBundled from [acme/frames](https://github.com/acme/frames).\n\n## Included skill folders\n\nCore: `frames`, `frames-creative`.\n\nUpdate: re-copy from upstream `skills/`.\n"
	const page = "<html><body><h4>Do</h4></body></html>"
	for _, test := range []struct {
		name, file, note string
		want             string
	}{
		{"listed sibling", "skills/frames-creative/show.html", note, upstreamListedReason},
		{"folder of the note", "skills/frames/show.html", note, upstreamListedReason},
		{"sibling that is not listed", "skills/reports/show.html", note, ""},
		{"copied once and then maintained", "skills/frames/show.html", strings.Replace(note, "re-copy from upstream", "edit these", 1), ""},
		{"note about no other repository", "skills/frames/show.html", "# Upstream\n\nRe-sync the API responses.\n", ""},
	} {
		files := map[string]string{"skills/frames/UPSTREAM.md": test.note, test.file: page}
		if reason := reasonFor(t, files, test.file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
	}
}
