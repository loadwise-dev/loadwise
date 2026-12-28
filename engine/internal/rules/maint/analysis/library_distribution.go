package analysis

import (
	"encoding/json"
	"io/fs"
	"path"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

func patchedDependency(files vfs.FS, root, file, text string) bool {
	if files == nil || root == "" || !libraryFolder.MatchString(file) || !fs.ValidPath(file) || strings.ContainsAny(file, "\\:") {
		return false
	}
	header := leadingComments(text[:min(len(text), generatedHeaderLength)])
	if strings.Count(header, "patched to ") < 2 {
		return false
	}
	name := strings.TrimSuffix(path.Base(file), ".js")
	manifest := moduleMetadata(files, path.Join(strings.ReplaceAll(root, "\\", "/"), path.Dir(path.Dir(file)), "package.json"))
	var pkg struct{ Dependencies map[string]string }
	return json.Unmarshal([]byte(manifest), &pkg) == nil && pkg.Dependencies[name] != "" && pkg.Dependencies["@types/"+name] != ""
}

// Some minifiers wrap output at a column limit. Require compact function syntax
// throughout the script and at the reported site, leaving local additions visible.
const wrappedLineBytes = 300

func lineWrappedBundle(source *ast.SourceFile) bool {
	const minBundleBytes = 64 * 1024
	text := source.Text()
	if len(text) < minBundleBytes {
		return false
	}
	starts := scanner.GetECMALineStarts(source)
	if len(starts) < 100 || len(text)/len(starts) < wrappedLineBytes ||
		strings.Count(text, "function(") < len(starts)/2 || strings.Count(text, ";") < 3*len(starts) {
		return false
	}
	packed := 0
	for index, start := range starts[:len(starts)-1] {
		if starts[index+1]-start >= wrappedLineBytes && text[start] != ' ' && text[start] != '\t' {
			packed++
		}
	}
	return packed*5 >= len(starts)*4
}

func compactFunctionLine(source *ast.SourceFile, line int) bool {
	starts := scanner.GetECMALineStarts(source)
	if line < 0 || line >= len(starts) {
		return false
	}
	end := len(source.Text())
	if line+1 < len(starts) {
		end = int(starts[line+1])
	}
	code := source.Text()[starts[line]:end]
	return len(code) >= wrappedLineBytes && strings.Contains(code, "function(") && !strings.Contains(code, ", ")
}
