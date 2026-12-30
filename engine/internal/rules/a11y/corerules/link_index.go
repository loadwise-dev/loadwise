package corerules

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/template"
)

const (
	// Two other entries named after their targets make a list of names, where one that reads "link" is also a name.
	minimumIndexEntries = 3
	indexedNameReason   = "This link is one entry of an index on this page where each link is named after its target, so its text is that target's name."
)

type indexEntriesKey struct{}

// namedAfterTarget is true when the text is the last part of the link's own fragment, as in `<a href="#io.link">link</a>`.
// Without the qualifier, `<a href="#about">about</a>` is an ordinary link of a menu.
func namedAfterTarget(element *template.MarkupElement) bool {
	if element.TagName != "a" || element.StaticText == nil {
		return false
	}
	href, _ := template.StaticAttributeText(element, "href")
	_, fragment, found := strings.Cut(href, "#")
	if !found {
		return false
	}
	qualifier := strings.LastIndexAny(fragment, ".:#-/")
	name := fragment[qualifier+1:]
	return qualifier > 0 && name != "" && strings.EqualFold(name, strings.TrimSpace(*element.StaticText))
}

func isIndexEntry(element *template.MarkupElement, document *template.MarkupDocument) bool {
	if !namedAfterTarget(element) {
		return false
	}
	return document.Memo(indexEntriesKey{}, func() any {
		count := 0
		for candidate := range template.Elements(document.Roots) {
			if namedAfterTarget(candidate) {
				count++
				if count == minimumIndexEntries {
					return true
				}
			}
		}
		return false
	}).(bool)
}
