package analysismodule

import (
	"fmt"
	"reflect"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
)

func TestPagesReadInParallelGiveTheSameScripts(t *testing.T) {
	files, pages := map[string]string{}, []string{}
	for number := range 3 * minimumPagesForWorkers {
		page := fmt.Sprintf("docs/%03d.html", number)
		pages = append(pages, page)
		files["/project/"+page] = fmt.Sprintf("<body><SCRIPT src='page%d.js'></SCRIPT></body>", number)
	}
	files["/project/docs/plain.html"] = "<body>A page about script tags</body>"
	pages = append(pages, "docs/plain.html", "docs/missing.html")
	fileSystem := vfstest.FromMap(files, true)
	input := entryPointInput{fileSystem: fileSystem, root: "/project"}
	oneByOne := pageScripts(input, pages)
	input.workers, input.newWorkerFS = 4, func() vfs.FS { return fileSystem }
	if together := pageScripts(input, pages); !reflect.DeepEqual(oneByOne, together) {
		t.Errorf("in parallel %q, one by one %q", together, oneByOne)
	}
	if want := []string{"page7.js"}; !reflect.DeepEqual(oneByOne[7], want) || oneByOne[len(pages)-1] != nil {
		t.Errorf("scripts = %q and %q, want %q and none", oneByOne[7], oneByOne[len(pages)-1], want)
	}
}

// JavaScript's `\s` accepts more characters after the tag name than Go's.
func TestPageScriptsAcceptJavaScriptWhitespaceAfterTheTagName(t *testing.T) {
	for _, space := range []string{" ", "\n", "/", "\v", "\u00a0"} {
		fileSystem := vfstest.FromMap(map[string]string{"/project/index.html": "<script" + space + "src='app.js'></script>"}, true)
		scripts := pageScripts(entryPointInput{fileSystem: fileSystem, root: "/project"}, []string{"index.html"})
		if want := [][]string{{"app.js"}}; !reflect.DeepEqual(scripts, want) {
			t.Errorf("after %q: scripts = %q, want %q", space, scripts, want)
		}
	}
}
