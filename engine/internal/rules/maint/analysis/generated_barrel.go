package analysis

import (
	"slices"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
)

var (
	barrelGeneratorHeader = jsre.MustCompile(`create-ts-index|barrelsby|create-index|\bctix\b|\b(?:auto-?)?generated\b`, "i")
	reExportStatement     = jsre.MustCompile(`^export\s+(?:type\s+)?(?:\*(?:\s+as\s+[\w$]+)?|\{[^}]*\})\s*from\s*['"][^'"\n]*['"][ \t]*;?`, "")
)

// GeneratedBarrel answers whether a file, relative to root, is an index that a generator wrote: its header says so
// and it holds nothing but re-exports. Nobody edits an import there, because the next run writes it again.
func GeneratedBarrel(fileSystem vfs.FS, root string) func(string) bool {
	known := map[string]bool{}
	return func(file string) bool {
		answer, found := known[file]
		if !found {
			answer = isGeneratedBarrel(fileSystem, tspath.CombinePaths(root, file))
			known[file] = answer
		}
		return answer
	}
}

func isGeneratedBarrel(fileSystem vfs.FS, path string) bool {
	content, ok := rule.ReadFileBytes(fileSystem, path)
	if !ok {
		return false
	}
	text := strings.TrimPrefix(string(content), "\uFEFF")
	return barrelGeneratorHeader.Test(leadingComments(text)) && onlyReExports(text)
}

// onlyReExports reads one statement at a time: a single pattern over the whole file backtracks without bound.
func onlyReExports(text string) bool {
	for {
		rest := strings.TrimSpace(text)
		rest = strings.TrimSpace(rest[len(leadingComments(rest)):])
		if rest == "" {
			return true
		}
		statement := reExportStatement.Exec(rest)
		if statement == nil {
			return false
		}
		written, _ := statement.Group(0)
		text = rest[len(written):]
	}
}

// authoredFirst turns a cycle so that it starts at an import someone can edit, preferably the one that leads back
// into the generated index. A cycle that already starts there, or has no authored file, keeps its order.
// isBarrel is nil when the caller cannot read the files.
func authoredFirst(cycle []*graphEdge, names []string, isBarrel func(string) bool) []*graphEdge {
	if isBarrel == nil || len(cycle) == 0 || !isBarrel(names[cycle[0].from]) {
		return cycle
	}
	isAuthored := func(edge *graphEdge) bool { return !isBarrel(names[edge.from]) }
	start := slices.IndexFunc(cycle, func(edge *graphEdge) bool { return isAuthored(edge) && isBarrel(names[edge.to]) })
	if start < 0 {
		start = slices.IndexFunc(cycle, isAuthored)
	}
	if start < 0 {
		return cycle
	}
	return slices.Concat(cycle[start:], cycle[:start])
}
