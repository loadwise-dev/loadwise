package coreautofocus

import (
	"sort"

	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
)

// IdsChanged collects the ids of the elements a script looks up and then changes, at the lookup itself or through the
// variable that holds the element. A page can ask about hundreds of ids, so its script is searched once for all.
// lookup captures the holding variable, "" without one, and the id. changedVariable captures a variable up to the
// change, and change matches from the end of either.
//
// Two functions often use one variable name for different elements, so a change counts for the last element the name
// received before it. A change written above every lookup, such as in a helper, counts for all of them.
func IdsChanged(source string, lookup, changedVariable, change *regexp.Regexp) map[string]bool {
	source = commentedOutCode.ReplaceAllString(source, "")
	ids := map[string]bool{}
	held := map[string][]heldElement{}
	for _, match := range lookup.FindAllStringSubmatchIndex(source, -1) {
		id := source[match[4]:match[5]]
		if change.MatchString(source[match[1]:]) {
			ids[id] = true
		}
		if match[2] >= 0 {
			name := source[match[2]:match[3]]
			held[name] = append(held[name], heldElement{match[0], id})
		}
	}
	if len(held) == 0 {
		return ids
	}
	for _, match := range changedVariable.FindAllStringSubmatchIndex(source, -1) {
		if !change.MatchString(source[match[3]:]) {
			continue
		}
		for _, element := range elementsHeldAt(held[source[match[2]:match[3]]], match[2]) {
			ids[element.id] = true
		}
	}
	return ids
}

var commentedOutCode = regexp.MustCompile(`(?m)^[ \t]*//[^\n]*$`)

type heldElement struct {
	position int
	id       string
}

// elementsHeldAt is the last of the elements, in source order, that the variable received before the position.
func elementsHeldAt(elements []heldElement, position int) []heldElement {
	next := sort.Search(len(elements), func(index int) bool { return elements[index].position >= position })
	if next == 0 {
		return elements
	}
	return elements[next-1 : next]
}
