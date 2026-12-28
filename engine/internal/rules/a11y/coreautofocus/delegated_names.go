package coreautofocus

import (
	"maps"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

// clickNames are the variables of a delegating handler at one place in it.
type clickNames struct {
	// clicked are the names of what was clicked or something around it.
	clicked map[string]bool
	// found are the names that hold something only when the click hit a native control.
	found map[string]bool
	// absent is what a found name holds otherwise, "null" or "undefined", and "" when that is not known.
	absent map[string]string
}

func newClickNames() clickNames {
	return clickNames{map[string]bool{}, map[string]bool{}, map[string]string{}}
}

func (names clickNames) copied() clickNames {
	return clickNames{maps.Clone(names.clicked), maps.Clone(names.found), maps.Clone(names.absent)}
}

// keepShared is called after code that may not have run: a name keeps only what held before that code too.
func (names clickNames) keepShared(before clickNames) {
	for name := range names.found {
		found := names.found[name] && before.found[name]
		aroundClick := (names.clicked[name] || names.found[name]) && (before.clicked[name] || before.found[name])
		names.found[name], names.clicked[name] = found, aroundClick && !found
		if names.absent[name] != before.absent[name] {
			names.absent[name] = ""
		}
	}
}

func (names clickNames) lostControl(before clickNames) bool {
	for name, found := range before.found {
		if found && !names.found[name] {
			return true
		}
	}
	return false
}

// emptyText is what `link?.href ?? ""` holds when the click hit no control.
const emptyText = `""`

// absentAs is what the value is when the click hit no control. `closest` answers null, a chain with `?.` undefined.
func (reader *clickReader) absentAs(value *ast.Node) string {
	value = bareExpression(value)
	switch {
	case value == nil || isUndefined(value):
		return "undefined"
	case value.Kind == ast.KindNullKeyword:
		return "null"
	case ast.IsBinaryExpression(value) && isShortCircuit(value) && isEmptyText(bareExpression(value.AsBinaryExpression().Right)):
		return emptyText
	case ast.IsIdentifier(value):
		return reader.absent[value.Text()]
	case ast.IsCallExpression(value) && reader.isClicked(calledOn(value)):
		if name := calledName(value); name == "closest" || name == "getAttribute" {
			return "null"
		}
		return ""
	case ast.IsPropertyAccessExpression(value) && reader.readsControlMark(value) || value.Flags&ast.NodeFlagsOptionalChain != 0:
		return "undefined"
	}
	return ""
}

// comparesToAbsent: the value equals the other side exactly when the click hit no control. `===` tells null and
// undefined apart, `==` does not.
func (reader *clickReader) comparesToAbsent(value, other *ast.Node, strict bool) bool {
	if other.Kind != ast.KindNullKeyword && !isUndefined(other) || !reader.readsControl(value) {
		return false
	}
	absent := reader.absentAs(value)
	return absent != "" && absent != emptyText && (!strict || absent == reader.absentAs(other))
}
