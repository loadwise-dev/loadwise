package sharedmisc

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/shared/model"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/osvfs"
)

// Components are extracted side by side, but the roots, the scripts and the skipped files keep the config's order.
func TestSelectKeepsTheOrderOfTheConfig(t *testing.T) {
	folder := t.TempDir()
	configRoots, wanted, skippedWanted := []string{}, []string{}, []string{}
	for index := range 60 {
		name := filepath.ToSlash(filepath.Join(folder, fmt.Sprintf("part%02d.vue", index)))
		configRoots = append(configRoots, name)
		text := fmt.Sprintf("<script lang=\"ts\">export const part = %d</script>", index)
		switch index % 4 {
		case 1:
			text = "<template><p/></template>"
		case 2:
			// Larger than the limit of a component source.
			text = strings.Repeat(" ", 1<<20+1)
			skippedWanted = append(skippedWanted, filepath.Base(name))
		default:
			wanted = append(wanted, name+".loadwise-script.ts")
		}
		if err := os.WriteFile(filepath.FromSlash(name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		plain := filepath.ToSlash(filepath.Join(folder, fmt.Sprintf("part%02d.ts", index)))
		configRoots, wanted = append(configRoots, plain), append(wanted, plain)
	}
	// A config can name a file twice.
	configRoots = append(configRoots, configRoots[0])
	skipped := []model.SkippedFile{}
	scripts := NewComponentScripts(osvfs.FS(), &skipped, strings.ToLower)
	everyFile := func(string) bool { return true }
	selection := scripts.Select(configRoots, everyFile, everyFile)
	got := make([]string, len(selection.Roots))
	for index, root := range selection.Roots {
		got[index] = filepath.ToSlash(root)
	}
	if !slices.Equal(got, wanted) {
		t.Errorf("roots:\n%v\nwant:\n%v", got, wanted)
	}
	skippedNames := []string{}
	for _, file := range skipped {
		skippedNames = append(skippedNames, filepath.Base(file.File))
	}
	if !slices.Equal(skippedNames, skippedWanted) {
		t.Errorf("skipped %v, want %v", skippedNames, skippedWanted)
	}
	if text, ok := scripts.Read(wanted[0]); !ok || !strings.Contains(text, "part = 0") {
		t.Errorf("the first script reads %q", text)
	}
	if again := scripts.Select(configRoots[:1], everyFile, everyFile); len(again.Roots) != 0 {
		t.Errorf("a component was selected twice: %v", again.Roots)
	}
}
