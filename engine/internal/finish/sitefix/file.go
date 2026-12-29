package sitefix

import (
	"strings"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// ScriptKindOf is the site-fix loader's scriptKinds table: the kind a file with this name parses as, or
// core.ScriptKindUnknown for a file that is not JavaScript or TypeScript (.vue, .prisma, .sql, ...).
func ScriptKindOf(name string) core.ScriptKind {
	switch strings.ToLower(Extname(name)) {
	case ".ts", ".mts", ".cts":
		return core.ScriptKindTS
	case ".tsx":
		return core.ScriptKindTSX
	case ".js", ".cjs", ".mjs":
		return core.ScriptKindJS
	case ".jsx":
		return core.ScriptKindJSX
	}
	return core.ScriptKindUnknown
}

// Extname is Node's path.extname for / or \ separated names: from the last dot of the base name, "" when the base name
// has no dot past its first character.
func Extname(name string) string {
	base := name[strings.LastIndexAny(name, `/\`)+1:]
	dot := strings.LastIndexByte(base, '.')
	if dot <= 0 || strings.Trim(base, ".") == "" {
		return ""
	}
	return base[dot:]
}

// NewFile is a loaded file. A JavaScript or TypeScript file gets source as its tree, or is parsed here when source is
// nil; any other file keeps a nil Source.
func NewFile(name string, absolute string, text string, source *ast.SourceFile) *File {
	file := &File{Name: name, Absolute: absolute, Text: text, LineStarts: LineStartsOf(text), ScriptKind: ScriptKindOf(absolute)}
	if file.ScriptKind == core.ScriptKindUnknown {
		return file
	}
	if source == nil {
		source = Parse(absolute, text, file.ScriptKind)
	}
	file.Source = source
	return file
}

// Parse is ts.createSourceFile(absolute, text, ScriptTarget.Latest, setParentNodes, scriptKind). typescript-go wants a
// normalized absolute name, so a Windows path is given forward slashes.
func Parse(absolute string, text string, kind core.ScriptKind) *ast.SourceFile {
	name := tspath.NormalizePath(absolute)
	if !tspath.IsRootedDiskPath(name) {
		name = tspath.CombinePaths("/", name)
	}
	options := ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}
	return parser.ParseSourceFile(options, text, kind)
}

// ParseErrorCount is fix-hunks parseErrorCount: how many syntax errors the text has when parsed as the file. It counts
// typescript-go's parse diagnostics, the counterpart of TypeScript's sourceFile.parseDiagnostics; the JavaScript-only
// grammar errors typescript-go keeps apart (JSDiagnostics) are, as in TypeScript, not parse diagnostics.
func ParseErrorCount(absolute string, kind core.ScriptKind, text string) int {
	return len(Parse(absolute, text, kind).Diagnostics())
}

// LineStartsOf is fix-hunks lineStartsOf: the byte offset of each line start, counting only \n as a break.
func LineStartsOf(text string) []int { return tsx.NewlineStarts(text) }

// LineOf is the zero-based line holding offset (fix-hunks lineOf, sql/locations findLineIndex).
func LineOf(lineStarts []int, offset int) int { return tsx.LineIndex(lineStarts, offset) }

// Start is node.getStart(sourceFile).
func Start(source *ast.SourceFile, node *ast.Node) int {
	return scanner.GetTokenPosOfNode(node, source, false)
}

// InnermostNodeAt is fix-hunks innermostNodeAt: the innermost node whose span, from its first token, holds offset.
// Later siblings that also hold it win, as in the JavaScript walk. The nodes typescript-go synthesizes from JSDoc in a
// JavaScript file are not visited, so the tree walked is TypeScript's.
func InnermostNodeAt(source *ast.SourceFile, offset int) *ast.Node {
	var found *ast.Node
	var visit func(node *ast.Node)
	visit = func(node *ast.Node) {
		if offset < node.Pos() || offset >= node.End() || offset < Start(source, node) {
			return
		}
		found = node
		tsx.ForEachChildUntil(node, func(child *ast.Node) bool {
			if child.Pos() > offset {
				return true
			}
			visit(child)
			return false
		})
	}
	visit(source.AsNode())
	return found
}

// NodeAt is fix-hunks nodeAtPosition.
func NodeAt(file *File, offset int) *ast.Node {
	if file == nil || file.Source == nil {
		return nil
	}
	return InnermostNodeAt(file.Source, offset)
}

// OffsetAt converts a finding's one-based line and UTF-16 column to a byte offset the way the JavaScript computes
// `lineStarts[line - 1] + column - 1`: the column may run past its line into the next ones, or past the end of the
// text, where the offset keeps counting.
func OffsetAt(file *File, line int, column int) int {
	start := file.LineStarts[line-1]
	units := column - 1
	if units <= 0 {
		return start + units
	}
	rest := file.Text[start:]
	offset := tsx.ByteOffset(rest, units)
	if offset == len(rest) {
		if length := tsx.UTF16Len(rest); units > length {
			return len(file.Text) + units - length
		}
	}
	return start + offset
}

// Location is where a finding sits: its file, the byte offset of its position and the innermost node there. A finding
// without a file has a zero Location with HasFile false.
type Location struct {
	HasFile bool
	File    *File
	Node    *ast.Node
	Offset  int
}

// Locate returns false when the finding does not point at a usable position.
func Locate(finding *jsv.Object, loader Loader) (Location, bool) {
	value := finding.Get("file")
	if jsv.IsUndefined(value) {
		return Location{}, true
	}
	name, ok := value.(string)
	if !ok {
		return Location{}, false
	}
	file := loader.Load(name)
	line, lineOK := finding.Int("line")
	column, columnOK := finding.Int("column")
	if file == nil || !lineOK || !columnOK || line < 1 || line > len(file.LineStarts) || column < 1 {
		return Location{}, false
	}
	offset := OffsetAt(file, line, column)
	if file.Source == nil {
		return Location{HasFile: true, File: file, Offset: offset}, true
	}
	node := NodeAt(file, offset)
	if node == nil {
		return Location{}, false
	}
	return Location{HasFile: true, File: file, Node: node, Offset: offset}, true
}

// IsInComponentScript is component-scripts isInComponentScript: whether a byte offset of a Vue or Svelte component lies
// in one of its script blocks.
func IsInComponentScript(absolute string, text string, offset int) bool {
	return sharedmisc.IsInComponentScript(absolute, text, offset)
}
