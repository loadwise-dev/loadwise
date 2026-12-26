package authorship

import (
	"strings"
	"testing"
)

func TestSiteSnapshots(t *testing.T) {
	const (
		generated = `<html><head><meta name=generator content="Hugo 0.79.1"></head></html>`
		handmade  = "<html>\n<head><title>Harbor</title></head>\n</html>"
		theme     = `<meta name="generator" content="WordPress 6.4">`
		page      = "/news/index.html"
	)
	minified := "<html>" + strings.Repeat("<p>x</p>", 400) + "</html>"
	for _, test := range []struct {
		name, front, sitemap string
		versions             []string
		want                 string
	}{
		{"generated front pages", generated, "sitemap.xml", []string{"v1.0", "v1.1", "v1.2"}, siteSnapshotReason},
		{"minified front pages", minified, "sitemap.xml", []string{"v0.1", "v0.2", "v0.3"}, siteSnapshotReason},
		{"bare numbers", generated, "sitemap.xml", []string{"1.0", "2.x", "3.0.1"}, siteSnapshotReason},
		{"written by hand", handmade, "sitemap.xml", []string{"v1.0", "v1.1", "v1.2"}, ""},
		{"theme that people edit", theme, "sitemap.xml", []string{"v1.0", "v1.1", "v1.2"}, ""},
		{"short pages on one line", "<p>moved</p>", "sitemap.xml", []string{"v1.0", "v1.1", "v1.2"}, ""},
		{"without a map of the site", generated, "robots.txt", []string{"v1.0", "v1.1", "v1.2"}, ""},
		{"two designs that began as a generated page", generated, "sitemap.xml", []string{"v1", "v2"}, ""},
		{"years", generated, "sitemap.xml", []string{"2019", "2020", "2021"}, ""},
	} {
		file := "archive/" + test.versions[0] + page
		project := houseProject(file, "<p>x</p>")
		for _, version := range test.versions {
			project["archive/"+version+"/index.html"] = test.front
			project["archive/"+version+"/"+test.sitemap] = "x"
		}
		project["archive/own/index.html"] = "<p>x</p>"
		if reason := reasonFor(t, project, file); reason != test.want {
			t.Errorf("%s: got %q", test.name, reason)
		}
		server := "archive/" + test.versions[0] + "/server.go"
		project[server] = "package main\n"
		if reason := reasonFor(t, project, server); reason != "" {
			t.Errorf("%s: the server of the site got %q", test.name, reason)
		}
		if reason := reasonFor(t, project, "archive/own/index.html"); reason != "" {
			t.Errorf("%s: the page beside the versions got %q", test.name, reason)
		}
	}
}

func TestIconFontPreview(t *testing.T) {
	const credit = `<a target="_blank" href="https://github.com/jaywcjlove/svgtofont">Created By svgtofont</a>`
	for text, want := range map[string]string{
		"<p>x</p>" + credit: generatorReason,
		`<p>Icons made with <a href="https://github.com/jaywcjlove/svgtofont">svgtofont</a></p>`: "",
	} {
		if reason := reasonFor(t, houseProject("web/fonts/preview.html", text), "web/fonts/preview.html"); reason != want {
			t.Errorf("%s: got %q", text, reason)
		}
	}
}
