package authorship

import "testing"

// addBook puts an unpacked e-book into a project.
func addBook(project map[string]string, folder, creator, publisher string) {
	project[folder+"/mimetype"] = "application/epub+zip"
	project[folder+"/META-INF/container.xml"] = `<container><rootfiles><rootfile full-path="EPUB/package.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`
	project[folder+"/EPUB/package.opf"] = `<package><metadata><dc:title>Tides</dc:title><dc:creator id="c1">` + creator + `</dc:creator><dc:publisher>` + publisher + `</dc:publisher></metadata></package>`
}

func TestPagesOfCollectedBooks(t *testing.T) {
	const page = "library/tides/EPUB/xhtml/title.html"
	shelve := func(publishers []string, creators ...string) map[string]string {
		project := houseProject(page, "<html><body><h1>Tides</h1></body></html>")
		for index, creator := range creators {
			addBook(project, []string{"library/tides", "library/storms", "library/ferries"}[index], creator, publishers[index])
		}
		return project
	}
	library := func(creators ...string) map[string]string {
		return shelve([]string{"Lantern Press", "Quill House", "Quill House"}, creators...)
	}
	published := library("Ada Moss", "Ben Reed", "Cleo Hart")
	addBook(published, "library/tides", "Ada Moss", "Harbor Trading Ltd.")
	owned := library("Ada Moss", "Ben Reed", "Cleo Hart")
	addBook(owned, "library/ferries", "Harbor Trading", "Quill House")
	unmarked := library("Ada Moss", "Ben Reed", "Cleo Hart")
	delete(unmarked, "library/tides/mimetype")
	beside := library("Ada Moss", "Ben Reed", "Cleo Hart")
	beside["library/index.html"] = "<html><body><h1>Books</h1></body></html>"
	checkOrigins(t, []originCase{
		{"books of three authors", page, library("Ada Moss", "Ben Reed", "Cleo Hart"), collectedBookReason},
		{"books of one author", page, library("Ada Moss", "Ada Moss", "Ada Moss"), ""},
		{"books that share a writer", page, library("Ada Moss", `Ben Reed</dc:creator><dc:creator>Ada Moss`, "Ben Reed"), ""},
		{"books of one publisher", page, shelve([]string{"Lantern Press", "Lantern Press", "Lantern Press"}, "Ada Moss", "Ben Reed", "Cleo Hart"), ""},
		{"two other authors beside the project", page, owned, ""},
		{"a single book", page, library("Ada Moss"), ""},
		{"written by the project", page, library("Harbor Trading", "Ben Reed", "Cleo Hart"), ""},
		{"published by the project", page, published, ""},
		{"folder that is no book", page, unmarked, ""},
		{"page beside the books", "library/index.html", beside, ""},
	})
}
