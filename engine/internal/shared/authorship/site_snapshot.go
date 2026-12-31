package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const siteSnapshotReason = "This file belongs to the built copy of a site, in a folder that keeps one version of it. Change the source of the site instead."

var (
	// v1.12, 2.x or version-3.0. A plain number also counts steps, and names a year.
	versionFolder = regexp.MustCompile(`(?i)^(?:(?:v|version-|release-)\d+(?:\.(?:\d+|x))*|\d+(?:\.(?:\d+|x))+)$`)
	// These generators add the tag with their own release to every page. People start from such a page too, so the tag
	// alone does not prove that a page is output.
	siteGenerator = regexp.MustCompile(`(?i)<meta\s[^>]*(?:name=["']?generator["']?[^>]*content=|content=)["']?(?:hugo|jekyll|hexo|eleventy|astro|gatsby|docusaurus|vuepress|vitepress|antora|quarto|mkdocs)[\s-]v?\d+\.\d`)
)

const (
	// A person can keep a page or two that a generator once wrote and edit them by hand.
	minSiteSnapshots = 3
	// A shorter page on one line, such as a redirect, is easily typed.
	minMinifiedPage = 2000
)

// inSiteSnapshot recognises archive/v1.12/ among other versions of the same site. The proof is about folders, because an
// archive can hold tens of thousands of pages. A build of a site writes pages and scripts only: the server or the
// sources of one version can sit beside them.
func (copies *Judge) inSiteSnapshot(file string) bool {
	if !isPage(file) && !isPlainScript(file) {
		return false
	}
	for start := 0; ; {
		length := strings.IndexByte(file[start:], '/')
		if length < 0 {
			return false
		}
		end := start + length
		if versionFolder.MatchString(file[start:end]) && copies.siteSnapshots(path.Dir(file[:end]))[file[start:end]] {
			return true
		}
		start = end + 1
	}
}

// siteSnapshots returns the names of the folders in parent that each hold a built version of a site.
func (copies *Judge) siteSnapshots(parent string) map[string]bool {
	if known, checked := copies.snapshotSites[parent]; checked {
		return known
	}
	built := make(map[string]bool)
	for _, name := range copies.files.GetAccessibleEntries(copies.root + "/" + parent).Directories {
		if versionFolder.MatchString(name) && copies.isBuiltSite(path.Join(parent, name)) {
			built[name] = true
		}
	}
	if len(built) < minSiteSnapshots {
		built = nil
	}
	copies.snapshotSites[parent] = built
	return built
}

// isBuiltSite needs the map of the whole site beside a front page that a tool wrote.
func (copies *Judge) isBuiltSite(folder string) bool {
	files := copies.filesIn(folder)
	if !slices.Contains(files, "sitemap.xml") || !slices.Contains(files, "index.html") {
		return false
	}
	page := copies.text(folder + "/index.html")
	return siteGenerator.MatchString(page) || isMinifiedPage(page)
}

func isMinifiedPage(text string) bool {
	text = strings.TrimSpace(text)
	return len(text) >= minMinifiedPage && !strings.Contains(text, "\n")
}
