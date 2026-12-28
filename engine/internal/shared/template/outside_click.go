package template

import (
	"slices"
	"strings"
)

// runsForClicksElsewhere is true for Alpine's `@click.outside` and `.away`: the handler runs for a click anywhere but
// on the element, so it is no click handler of the element at all.
func runsForClicksElsewhere(name string) bool {
	event, listens := strings.CutPrefix(name, "@")
	if !listens {
		if event, listens = strings.CutPrefix(name, "x-on:"); !listens {
			return false
		}
	}
	parts := strings.Split(event, ".")
	return parts[0] == "click" && (slices.Contains(parts[1:], "outside") || slices.Contains(parts[1:], "away"))
}
