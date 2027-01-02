package secexposure

import "testing"

func TestContainsFold(t *testing.T) {
	for _, text := range []string{"before", "x.BEFORE(", "addBeforeSave", "bbefore"} {
		if !ContainsFold(text, "before") {
			t.Errorf("%q names the fragment", text)
		}
	}
	for _, text := range []string{"", "befor", "be fore", "bef\u00f6re"} {
		if ContainsFold(text, "before") {
			t.Errorf("%q does not name the fragment", text)
		}
	}
}
