package coreautofocustemplate

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestSiblingLimitCountsScriptsOnly(t *testing.T) {
	files := map[string]string{
		"/app/z.ts": "@Component({ templateUrl: './panel.html', styleUrl: './panel.css' }) class Panel {}",
	}
	for index := range maxSiblingScriptCount {
		files[fmt.Sprintf("/app/folder%d.ts/readme.md", index)] = ""
	}
	siblings := readSiblingTemplates(vfstest.FromMap(files, true), "/app")
	if siblings.incomplete || !siblings.stylesByTemplate.Has("panel.html") {
		t.Fatal("directories with a .ts suffix should not displace the component script")
	}
}

// Past the sibling limit, or beside an oversized sibling, a component template's styles stay unknown.
func TestUncertainSiblingStylesStayLocalToComponentTemplates(t *testing.T) {
	const markup = `<img style="display:none" src="a.png">` + "\n" + `<img style="display:none !important" src="b.png">`
	files := map[string]string{"/app/card.component.html": markup, "/app/page.html": markup}
	for index := range maxSiblingScriptCount {
		files[fmt.Sprintf("/app/helper%d.ts", index)] = ""
	}
	lines := func(name string) []any {
		findings, _ := AnalyzeTemplateFile(vfstest.FromMap(files, true), name, markup, nil)
		found := []any{}
		for _, finding := range findings {
			line, _ := finding.Get("line")
			found = append(found, fmt.Sprint(line))
		}
		return found
	}
	for _, name := range []string{"/app/card.component.html", "/app/page.html"} {
		if got := lines(name); len(got) != 0 {
			t.Errorf("%s within the limit: lines %v", name, got)
		}
	}
	files["/app/extra.ts"] = ""
	if got := lines("/app/card.component.html"); fmt.Sprint(got) != "[1]" {
		t.Errorf("component template past the limit: lines %v", got)
	}
	if got := lines("/app/page.html"); len(got) != 0 {
		t.Errorf("ordinary page past the limit: lines %v", got)
	}

	files = map[string]string{
		"/app/a.ts": "@Component({ templateUrl: './page.html', styleUrl: './other.css' }) class Other {}" + strings.Repeat(" ", 1<<20),
		"/app/b.ts": "@Component({ templateUrl: './panel.html', styleUrl: './panel.css' }) class Panel {}",
	}
	for name, want := range map[string]string{"/app/page.html": "[]", "/app/card.component.html": "[1]", "/app/panel.html": "[1]"} {
		if got := lines(name); fmt.Sprint(got) != want {
			t.Errorf("%s beside an oversized sibling: lines %v, want %s", name, got, want)
		}
	}
}
