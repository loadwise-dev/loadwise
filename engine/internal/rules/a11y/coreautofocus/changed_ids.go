package coreautofocus

import "regexp"

// IdsChanged collects the ids of the elements a script looks up and then changes, at the lookup itself or through the
// variable that holds the element. A page can ask about hundreds of ids, so its script is searched once for all.
// lookup captures the holding variable, "" without one, and the id. changedVariable captures a variable up to the
// change, and change matches from the end of either.
func IdsChanged(source string, lookup, changedVariable, change *regexp.Regexp) map[string]bool {
	changed := map[string]bool{}
	for _, match := range changedVariable.FindAllStringSubmatchIndex(source, -1) {
		if change.MatchString(source[match[3]:]) {
			changed[source[match[2]:match[3]]] = true
		}
	}
	ids := map[string]bool{}
	for _, match := range lookup.FindAllStringSubmatchIndex(source, -1) {
		heldAndChanged := match[2] >= 0 && changed[source[match[2]:match[3]]]
		if heldAndChanged || change.MatchString(source[match[1]:]) {
			ids[source[match[4]:match[5]]] = true
		}
	}
	return ids
}
