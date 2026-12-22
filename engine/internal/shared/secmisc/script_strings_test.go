package secmisc

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/yamlkit"
)

func TestScriptStringsReadsOneLevelOfNestedLists(t *testing.T) {
	document := yamlkit.ParseDocument("script:\n  - a\n  - [b, 1, c]\n  - d\n", nil)
	root := yamlkit.AsMap(document.Contents)
	var found []string
	for _, script := range ScriptStrings(MapValues(root)[0]) {
		found = append(found, script.Value.(string))
	}

	if expected := []string{"a", "b", "c", "d"}; !slices.Equal(found, expected) {
		t.Errorf("scripts %v, want %v", found, expected)
	}
}
