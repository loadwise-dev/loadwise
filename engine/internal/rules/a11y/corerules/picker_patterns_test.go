package corerules

import "testing"

func TestPickerClicksMatchWholeAliases(t *testing.T) {
	const source = `const file = document.getElementById("upload");
const other$ = document.getElementById("upload");`
	for script, want := range map[string]bool{
		"prefixfile.click()": false,
		"$file.click()":      false,
		"file!.click()":      true,
		"other$?.click()":    true,
		"other$?.click(); file.style.display = 'block'": false,
	} {
		if got := opensHiddenFilePicker("upload", source+script); got != want {
			t.Errorf("%q: got %v, want %v", script, got, want)
		}
	}
}

func TestKeepShowingPropertiesBetweenUnrelatedWrites(t *testing.T) {
	const source = `a.style['color'];b.style[ "DISPLAY" ];c.style["font-size"];d.style['visibility']`
	const want = `a ;b.style[ "DISPLAY" ];c ;d.style['visibility']`
	if got := withoutUnrelatedProperties(source); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
