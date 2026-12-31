package editorsetup

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The launcher keeps the same list, because it starts before the engine does.
func TestTheLauncherPassesTheSameVariablesOn(t *testing.T) {
	source, err := os.ReadFile("../../../lib/shared/system/child-environment.ts")
	if err != nil {
		t.Fatal(err)
	}
	list := regexp.MustCompile("(?s)new Set\\(\\s*`(.*?)`").FindSubmatch(source)
	if list == nil {
		t.Fatal("no list of inherited names in child-environment.ts")
	}
	launcher := strings.Fields(string(list[1]))
	for _, name := range launcher {
		if !slices.Contains(inheritedNames, name) {
			t.Errorf("only the launcher passes on %s", name)
		}
	}
	for _, name := range inheritedNames {
		if !slices.Contains(launcher, name) {
			t.Errorf("only the engine passes on %s", name)
		}
	}
}
