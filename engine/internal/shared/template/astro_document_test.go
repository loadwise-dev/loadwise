package template_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/engine/scanservice"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/third_party/astrocompiler"
)

type astroScanFS struct {
	vfs.FS
	scan *rule.Scan
}

func (files *astroScanFS) LoadwiseScan() *rule.Scan { return files.scan }

// astroOutline lists the intrinsic elements of a page with their positions, as the rules read them.
func astroOutline(t *testing.T, source string) string {
	t.Helper()
	parsed, err := astrocompiler.ParseDocument("/page.astro", source)
	if err != nil {
		t.Fatal(err)
	}
	scan := &rule.Scan{}
	services := scanservice.New("/package")
	services.AddDocument("astro", "/page.astro", parsed)
	scanservice.Install(scan, services)
	files := &astroScanFS{FS: vfstest.FromMap(map[string]string{"/page.astro": source}, true), scan: scan}
	document := template.AstroDocument(files, "/page.astro", source)
	if document == nil {
		return "unreadable"
	}
	var outline []string
	for _, element := range template.WalkElements(document.Roots) {
		outline = append(outline, fmt.Sprintf("%s@%d:%d", element.TagName, element.Line, element.Column))
	}
	return strings.Join(outline, " ")
}

// A page that writes its own <html> kept none of its elements, so no rule read it.
func TestAstroPagesKeepTheElementsInsideAWrittenHtmlElement(t *testing.T) {
	for name, page := range map[string]struct{ source, outline string }{
		"one line":          {`<html><head><title>Shop</title></head><body><img src="a.png" /></body></html>`, "html@1:1 head@1:7 title@1:13 body@1:39 img@1:45"},
		"frontmatter":       {"---\nconst a = 1;\n---\n<html>\n<body>\n<img src=\"a.png\" />\n</body>\n</html>\n", "html@4:1 body@5:1 img@6:1"},
		"doctype":           {"<!doctype html>\n<html lang=\"en\">\n<head><title>Shop</title></head>\n<body><p>x</p></body>\n</html>\n", "html@2:1 head@3:1 title@3:7 body@4:1 p@4:7"},
		"unclosed":          {"<html>\n<body>\n<img src=\"a.png\" />\n", "html@1:1 body@2:1 img@3:1"},
		"end tags left out": {"<ul>\n<li><img src=\"a.png\" />\n<li><img src=\"b.png\" />\n</ul>\n", "ul@1:1 li@2:1 img@2:5 li@3:1 img@3:5"},
		"tag in a script":   {"---\nconst shell = '<html>';\n---\n<html>\n<head></head>\n<body><p>x</p></body>\n</html>\n", "html@4:1 head@5:1 body@6:1 p@6:7"},
		"without html":      {"<div><img src=\"a.png\" /></div>\n", "div@1:1 img@1:6"},
	} {
		if outline := astroOutline(t, page.source); outline != page.outline {
			t.Errorf("%s: got %s, want %s", name, outline, page.outline)
		}
	}
}
