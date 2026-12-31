package authorship

import (
	"path"
	"slices"
	"strings"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

const collectedBookReason = "This page belongs to an unpacked e-book, one of several by different authors in this project. Its publisher maintains it; check upstream before editing the copy."

const (
	bookContainer = "container.xml"
	bookFolder    = "META-INF"
	bookMediaType = "application/epub+zip"
	// A writer keeps books of their own, and perhaps one by a friend. A reader app collects them. Several authors under
	// one publisher, or none, may be the team or the house that keeps the project.
	minBookAuthors    = 3
	minBookPublishers = 2
)

var (
	bookPackage = regexp.MustCompile(`<rootfile\b[^>]*?\bfull-path=["']([^"']+)["']`)
	bookCredit  = regexp.MustCompile(`<dc:(creator|publisher)\b[^>]*>\s*([^<]*[^<\s])\s*</dc:`)
)

// inCollectedBook recognises a page of a book that the project keeps beside books of other authors.
func (copies *Judge) inCollectedBook(file string) bool {
	if !isPage(file) || len(copies.filesByName()[bookContainer]) == 0 {
		return false
	}
	if copies.books == nil {
		copies.books = copies.collectedBooks()
	}
	for folder := path.Dir(file); folder != "."; folder = path.Dir(folder) {
		if foreign, isBook := copies.books[folder]; isBook {
			return foreign
		}
	}
	return false
}

// collectedBooks maps the folder of each unpacked book to whether somebody else wrote it, and is empty for a project
// without enough other authors and publishers to be a collection. The project's own books among them stay its own.
func (copies *Judge) collectedBooks() map[string]bool {
	books, authors, publishers := map[string]bool{}, map[string]bool{}, map[string]bool{}
	authorGroups := 0
	for _, container := range copies.filesByName()[bookContainer] {
		folder := path.Dir(path.Dir(container))
		if path.Base(path.Dir(container)) != bookFolder || strings.TrimSpace(copies.text(path.Join(folder, "mimetype"))) != bookMediaType {
			continue
		}
		creators, publisher := copies.bookCredits(folder, container)
		foreign := len(creators) > 0 && !slices.ContainsFunc(slices.Concat(creators, publisher), copies.identity().owns)
		books[folder] = foreign
		if !foreign {
			continue
		}
		// Books that share a writer count once, whoever wrote along.
		if !slices.ContainsFunc(creators, func(name string) bool { return authors[name] }) {
			authorGroups++
		}
		for _, name := range creators {
			authors[name] = true
		}
		for _, name := range publisher {
			publishers[name] = true
		}
	}
	if authorGroups < minBookAuthors || len(publishers) < minBookPublishers {
		return map[string]bool{}
	}
	return books
}

// bookCredits reads the names from the package file that the container points to.
func (copies *Judge) bookCredits(folder, container string) (creators, publishers []string) {
	located := bookPackage.FindStringSubmatch(copies.text(container))
	if located == nil {
		return nil, nil
	}
	for _, credit := range bookCredit.FindAllStringSubmatch(copies.text(path.Join(folder, located[1])), -1) {
		name := strings.ToLower(credit[2])
		if credit[1] == "creator" {
			creators = append(creators, name)
		} else {
			publishers = append(publishers, name)
		}
	}
	return creators, publishers
}
