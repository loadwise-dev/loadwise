package tui

// keyboard.ts.

import (
	"strings"
	"unicode"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
)

// detailStep is how many lines [ and ] scroll the detail pane.
const detailStep = 3

// key is the Key of node:readline.
type key struct {
	name              string
	ctrl, meta, shift bool
}

var shortcuts = map[string]action{
	"k": {kind: actionMove, delta: -1},
	"j": {kind: actionMove, delta: 1},
	"l": {kind: actionExpandOrDetail},
	"g": {kind: actionTop},
	"G": {kind: actionBottom},
	"n": {kind: actionJumpFinding, delta: 1},
	"N": {kind: actionJumpFinding, delta: -1},
	"[": {kind: actionScrollDetail, delta: -detailStep},
	"]": {kind: actionScrollDetail, delta: detailStep},
	"a": {kind: actionToggleAllGroups},
	"1": {kind: actionSetMode, text: modeRule},
	"2": {kind: actionSetMode, text: modeFile},
	"3": {kind: actionSetMode, text: modeFlat},
	"0": {kind: actionResetFilters},
	"/": {kind: actionStartSearch},
	"s": {kind: actionCycleSeverity},
	"c": {kind: actionCycleChecker},
	"x": {kind: actionToggleFixable},
	"?": {kind: actionToggleHelp},
	"h": {kind: actionToggleHelp},
}

var namedKeys = map[string]action{
	"home":   {kind: actionTop},
	"end":    {kind: actionBottom},
	"up":     {kind: actionMove, delta: -1},
	"down":   {kind: actionMove, delta: 1},
	"left":   {kind: actionCollapseOrParent},
	"right":  {kind: actionExpandOrDetail},
	"return": {kind: actionToggle},
	"enter":  {kind: actionToggle},
	"space":  {kind: actionToggle},
	"tab":    {kind: actionCycleMode},
}

// navigationAction is the action of a key outside the search box; kind actionNone when it has none.
func navigationAction(text string, pressed key, listHeight int) action {
	switch {
	case pressed.ctrl && pressed.name == "u":
		return shortcuts["["]
	case pressed.ctrl && pressed.name == "d":
		return shortcuts["]"]
	case pressed.shift && pressed.name == "tab":
		return action{kind: actionCycleMode, delta: -1}
	case pressed.name == "pageup":
		return action{kind: actionMove, delta: -listHeight}
	case pressed.name == "pagedown":
		return action{kind: actionMove, delta: listHeight}
	}
	if named, ok := namedKeys[pressed.name]; ok {
		return named
	}
	return shortcuts[text]
}

func isSearchControl(character rune) bool {
	return unicode.In(character, unicode.Cc, unicode.Bidi_Control, unicode.Zl, unicode.Zp)
}

func searchAction(query, text string, pressed key) action {
	switch {
	case pressed.name == "escape":
		return action{kind: actionClearSearch}
	case pressed.name == "return" || pressed.name == "enter":
		return action{kind: actionEndSearch}
	case pressed.ctrl && pressed.name == "u":
		return action{kind: actionSetQuery}
	case pressed.ctrl && pressed.name == "w":
		kept := jskit.TrimEnd(query)
		kept = strings.TrimRightFunc(kept, func(character rune) bool { return !jskit.IsWhitespace(character) })
		return action{kind: actionSetQuery, text: kept}
	case pressed.name == "backspace":
		last := 0
		for index := 0; index < len(query); index += nextCluster(query[index:]) {
			last = index
		}
		return action{kind: actionSetQuery, text: query[:last]}
	}
	if text != "" && !pressed.ctrl && !pressed.meta && strings.IndexFunc(text, isSearchControl) < 0 {
		return action{kind: actionSetQuery, text: query + text}
	}
	return action{}
}
