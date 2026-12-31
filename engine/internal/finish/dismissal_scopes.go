package finish

import (
	"sort"
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	regexp "github.com/loadwise-dev/loadwise/engine/internal/lazyregexp"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

type scopeLookup func(line, column int) any

func (d *Dismissals) indexScopes(file, text string, lines []string) scopeLookup {
	switch {
	case scriptFile.MatchString(file):
		var source *ast.SourceFile
		if d.env.Sources != nil {
			source = d.env.Sources.Tree(file)
		}
		if source == nil || source.Text() != text {
			source = parseLatest(file, text)
		}
		at := ScriptScopes(source)
		return func(line, column int) any { return at(line, column) }
	case strings.HasSuffix(strings.ToLower(file), ".py"):
		return pythonScopes(lines)
	default:
		return func(int, int) any { return nil }
	}
}

var pythonDeclaration = regexp.MustCompile(`^(?:(?:async\s+)?def|class)\s+([^\s(:\[]+)`)

func pythonScopes(lines []string) scopeLookup {
	type declaration struct {
		indent int
		names  []string
	}
	stack := []declaration{{-1, []string{}}}
	names := make([][]string, len(lines))
	for index, line := range lines {
		code := jskit.TrimStart(line)
		indent := tsx.UTF16Len(line[:len(line)-len(code)])
		if code != "" && !strings.ContainsRune("#)]}", rune(code[0])) {
			for stack[len(stack)-1].indent >= indent {
				stack = stack[:len(stack)-1]
			}
		}
		enclosing := stack[len(stack)-1].names
		if header := pythonDeclaration.FindStringSubmatch(code); header != nil {
			enclosing = append(enclosing[:len(enclosing):len(enclosing)], header[1])
			stack = append(stack, declaration{indent, enclosing})
		}
		names[index] = enclosing
	}
	return func(line, column int) any {
		if line < 1 || line > len(names) {
			return []string{}
		}
		return names[line-1]
	}
}

type scopeBoundary struct {
	offset int
	names  []string
}

func namesScope(node *ast.Node) bool {
	return ast.IsFunctionLike(node) || ast.IsClassLike(node) || node.Kind == ast.KindModuleDeclaration ||
		node.Kind == ast.KindVariableDeclaration || node.Kind == ast.KindPropertyAssignment
}

func scopeBoundaries(source *ast.SourceFile) []scopeBoundary {
	var boundaries []scopeBoundary
	var visit func(node *ast.Node, names []string)
	visit = func(node *ast.Node, names []string) {
		var name *ast.Node
		if node.Kind != ast.KindSourceFile && namesScope(node) {
			name = node.Name()
		}
		inner := names
		if name != nil {
			start := scanner.GetTokenPosOfNode(node, source, false)
			inner = append(append([]string{}, names...), source.Text()[scanner.GetTokenPosOfNode(name, source, false):name.End()])
			boundaries = append(boundaries, scopeBoundary{start, inner})
		}
		node.ForEachChild(func(child *ast.Node) bool {
			if !tsx.IsReparsed(child) {
				visit(child, inner)
			}
			return false
		})
		if name != nil {
			boundaries = append(boundaries, scopeBoundary{node.End(), names})
		}
	}
	visit(source.AsNode(), []string{})
	return boundaries
}

// ScriptScopes returns the enclosing declaration names at a 1-based editor
// position. The syntax operation and scan use the same declaration boundaries.
func ScriptScopes(source *ast.SourceFile) func(int, int) []string {
	boundaries := scopeBoundaries(source)
	starts := source.ECMALineMap()
	return func(line, column int) []string {
		if line < 1 || line > len(starts) {
			return []string{}
		}
		start := int(starts[line-1])
		offset := start + tsx.ByteOffset(source.Text()[start:], column-1)
		after := sort.Search(len(boundaries), func(index int) bool { return boundaries[index].offset > offset })
		if after == 0 {
			return []string{}
		}
		return boundaries[after-1].names
	}
}
