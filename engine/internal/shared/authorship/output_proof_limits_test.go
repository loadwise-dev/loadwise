package authorship

import (
	"maps"
	"strings"
	"testing"
)

type proofLimit struct {
	name  string
	extra map[string]string
	want  string
}

func checkProofLimits(t *testing.T, base map[string]string, file string, limits []proofLimit) {
	t.Helper()
	for _, limit := range limits {
		files := maps.Clone(base)
		maps.Copy(files, limit.extra)
		if reason := reasonFor(t, files, file); reason != limit.want {
			t.Errorf("%s: got %q", limit.name, reason)
		}
	}
}

func TestPagesThatPeopleEditAfterAScript(t *testing.T) {
	rendered := strings.NewReplacer("$$$TITLE$$$", "Camera", "$$$MAIN$$$", "<p>A camera.</p>").Replace(pageSkeleton)
	base := map[string]string{
		"package.json": `{"scripts":{"docs":"python tools/docs.py"}}`, "tools/docs.py": docsScript, "tools/lib/writer.py": docsModule,
		"docs/source/Template.html": pageSkeleton, "docs/Camera.html": rendered,
	}
	literal := func(target string) string {
		return "const page = `" + strings.NewReplacer("$$$TITLE$$$", "${title}", "$$$MAIN$$$", "${main}").Replace(pageSkeleton) + "`;\nfs.writeFileSync(" + target + ", page);\n"
	}
	node := func(target string) map[string]string {
		return map[string]string{"package.json": `{"scripts":{"docs":"node tools/docs.js"}}`, "tools/docs.js": literal(target)}
	}
	checkProofLimits(t, base, "docs/Camera.html", []proofLimit{
		{"rendered on every run", nil, renderedReason},
		{"named with its folder", node("'./docs/Camera.html'"), renderedReason},
		{"new page for a name on the command line", map[string]string{"tools/docs.py": docsScript + "name = sys.argv[1]\n"}, ""},
		{"new page for a name that the script asks for", map[string]string{"tools/docs.py": docsScript + "name = input('Page name: ')\n"}, ""},
		{"existing page is kept", map[string]string{"tools/docs.py": docsScript + "if os.path.exists(target):\n    sys.exit(1)\n"}, ""},
		{"another template with the same frame", map[string]string{"docs/Camera.html": strings.Replace(pageSkeleton, "</body>", "<footer></footer>\n</body>", 1)}, ""},
		{"output with the same name in another folder", node("'dist/site/Camera.html'"), ""},
		{"output in a folder below", node("'docs/api/' + name + '.html'"), ""},
	})
	root := maps.Clone(base)
	maps.Copy(root, node("path.join('dist', 'index.html')"))
	root["index.html"] = rendered
	if reason := reasonFor(t, root, "index.html"); reason != "" {
		t.Errorf("source page at the root: got %q", reason)
	}
}

func TestUpstreamNotesThatDoNotCoverAFolder(t *testing.T) {
	const intro = "Bundled from [acme/frames](https://github.com/acme/frames).\n\n"
	const update = "\nUpdate: re-copy from upstream.\n"
	const listed = intro + "## Included folders\n\n`frames`, `reports`\n" + update
	const page = "<html><body><h4>Do</h4></body></html>"
	base := map[string]string{"frames/UPSTREAM.md": listed, "reports/show.html": page, "frames/show.html": page}
	checkProofLimits(t, base, "reports/show.html", []proofLimit{
		{"listed", nil, upstreamListedReason},
		{"folders inside the copy", map[string]string{"frames/UPSTREAM.md": intro + "## Included folders\n\n`reports`, `test`\n" + update}, ""},
		{"folders that are not copied", map[string]string{"frames/UPSTREAM.md": intro + "## Included folders\n\n`frames`\n\n## Folders not included\n\n`reports`\n" + update}, ""},
		{"line about own folders", map[string]string{"frames/UPSTREAM.md": intro + "## Included folders\n\nCopied: `frames`\nNot from upstream: `reports`\n" + update}, ""},
		{"local changes", map[string]string{"frames/UPSTREAM.md": listed + "Keep our local changes to the exporter.\n"}, ""},
		{"adapted copy", map[string]string{"frames/UPSTREAM.md": listed + "\n## Local adaptations\n\n- The exporter falls back to the CPU.\n"}, ""},
		{"never copied again", map[string]string{"frames/UPSTREAM.md": strings.Replace(listed, "Update: re-copy", "Do not re-copy", 1)}, ""},
	})
	checkProofLimits(t, base, "frames/show.html", []proofLimit{
		{"one copied file", map[string]string{"frames/UPSTREAM.md": "The date parser was copied from https://github.com/acme/dates. Re-sync it after a release.\n"}, ""},
	})
}
