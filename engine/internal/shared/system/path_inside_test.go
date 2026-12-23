package system

import "testing"

func TestIsParentRelative(t *testing.T) {
	for _, name := range []string{"..", "../outside", `..\outside`} {
		if !IsParentRelative(name) {
			t.Errorf("missed parent in %q", name)
		}
	}
	for _, name := range []string{"", ".", "..config.ts", "..env/file", `..env\file`, ".../file"} {
		if IsParentRelative(name) {
			t.Errorf("mistook %q for a parent", name)
		}
	}
}
