package edithook

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// The hook's starter skips the engine for files no checker handles, by the list beside it. This fails when the list
// is not the one isCheckedFile uses.
func TestStarterListMatchesTheCheckedFiles(t *testing.T) {
	content, err := os.ReadFile(filepath.Join("..", "..", "..", "agent", "hooks", "checked-files.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list struct {
		Extensions []string `json:"extensions"`
		Markup     string   `json:"markup"`
		Dockerfile string   `json:"dockerfile"`
	}
	if err := json.Unmarshal(content, &list); err != nil {
		t.Fatal(err)
	}
	extensions := append(slices.Clone(sourceExtensions), ".sql")
	for extension := range polyglotChecker {
		extensions = append(extensions, extension)
	}
	slices.Sort(extensions)
	if !slices.Equal(list.Extensions, extensions) {
		t.Errorf("extensions: %v, want %v", list.Extensions, extensions)
	}
	// The starter compiles both with the flags that stand for (?i).
	if "(?i)"+list.Markup != markupFile.String() || "(?i)"+list.Dockerfile != dockerfileName.String() {
		t.Errorf("patterns: %q %q, want %q %q", list.Markup, list.Dockerfile, markupFile, dockerfileName)
	}
}
