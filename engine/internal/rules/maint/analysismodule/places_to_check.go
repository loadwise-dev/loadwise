package analysismodule

import (
	"cmp"
	"iter"
	"slices"
	"strings"
)

type placeKind int

const (
	// wordPlace is a word that a search looks for.
	wordPlace placeKind = iota
	// filledPlace is the bracket after `$` or `#` that a value is filled in between.
	filledPlace
	// patternPlace is the star of a pattern such as src/jobs/*.ts.
	patternPlace
	// joinedPlace is the quote that ends a string to which another value is added.
	joinedPlace
)

// placeToCheck is where a text may name a candidate. Only a word has an end.
type placeToCheck struct {
	kind       placeKind
	start, end int
}

// placesToCheck are the places that may name a candidate, in the order of the text.
func (document *mentionDocument) placesToCheck(words []placeToCheck, configuresBundler bool) []placeToCheck {
	places := words
	if document.kind != documentMentions {
		places = document.appendFilledPlaces(places)
	}
	for star := range positionsOf(document.text, '*') {
		if document.endsFolder(star) && (configuresBundler || document.looksFilesUp()) {
			places = append(places, placeToCheck{kind: patternPlace, start: star})
		}
	}
	if document.kind == scriptMentions {
		for quote := range document.joinedStrings() {
			places = append(places, placeToCheck{kind: joinedPlace, start: quote})
		}
	}
	if len(places) > len(words) {
		slices.SortFunc(places, func(left, right placeToCheck) int { return cmp.Compare(left.start, right.start) })
	}
	return places
}

func (document *mentionDocument) appendFilledPlaces(places []placeToCheck) []placeToCheck {
	for _, sign := range []byte{'$', '#'} {
		for marker := range positionsOf(document.text, sign) {
			if marker+1 < len(document.text) && document.opensFilledName(marker+1) {
				places = append(places, placeToCheck{kind: filledPlace, start: marker + 1})
			}
		}
	}
	return places
}

// positionsOf yields where the character is in the text.
func positionsOf(text string, character byte) iter.Seq[int] {
	return func(yield func(position int) bool) {
		for from := 0; ; {
			next := strings.IndexByte(text[from:], character)
			if next < 0 || !yield(from+next) {
				return
			}
			from += next + 1
		}
	}
}

// joinedStrings yields the quote at the end of each string that is a path and to which another value is added.
func (document *mentionDocument) joinedStrings() iter.Seq[int] {
	return func(yield func(quote int) bool) {
		for plus := range positionsOf(document.text, '+') {
			if quote := len(strings.TrimRight(document.text[:plus], " ")) - 1; quote >= 0 && document.opensJoin(quote) && !yield(quote) {
				return
			}
		}
	}
}
