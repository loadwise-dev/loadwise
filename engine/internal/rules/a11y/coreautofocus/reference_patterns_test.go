package coreautofocus

import (
	"slices"
	"testing"
)

func TestClosingRecognizesLiteralDollarNames(t *testing.T) {
	for _, handler := range []string{"set$open(false)", "setIs$Open(false)", "$open = false"} {
		layer := closingOf("{ "+handler+" }", nil)
		if layer.clears == nil || !layer.clears.MatchString(handler) || layer.clears.MatchString("setOpen(false)") || layer.clears.MatchString("set$open(true)") {
			t.Errorf("wrong closing control for %q", handler)
		}
	}
}

func TestViewChildNamingTracksOnlyTheReferencedElement(t *testing.T) {
	const script = `@ViewChild('save') private saveButton;
@ViewChild('close') public readonly closeButton;
this.saveButton.nativeElement.title = "Save";
const target = this.closeButton?.nativeElement;
target.setAttribute("aria-label", "Close");`
	if !writesNameByReference(script, "save") || !writesNameByReference(script, "close") {
		t.Error("missed direct or aliased name")
	}
	if writesNameByReference("Other"+script[1:], "save") || writesNameByReference(script, "exit") {
		t.Error("matched unrelated decorator or reference")
	}
}

func TestPicksAtKeepsFirstCallForEachHeldEntry(t *testing.T) {
	const code = `const first = users[cursor]; const last$ = orders[cursor];
pick(first.id, event); pick(last$.name, true); pick(first.title);`
	want := []keyPick{{list: "users", property: ".id"}, {list: "orders", property: ".name", further: ",true"}}
	if got := picksAt(code, "pick", "cursor"); !slices.Equal(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}
