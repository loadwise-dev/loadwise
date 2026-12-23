package parser

import (
	"github.com/microsoft/typescript-go/internal/ast"
	"github.com/microsoft/typescript-go/internal/core"
	"github.com/microsoft/typescript-go/internal/diagnostics"
	"github.com/microsoft/typescript-go/internal/tspath"
)

const (
	// MaxNesting is how deep the parser may recurse and how deep a parsed tree may be. The parser, binder, checker
	// and Loadwise's rules walk trees recursively, and a Go stack overflow ends the process. Several of those walks
	// are quadratic in the depth too. Node's engine overflows its own stack before this depth.
	MaxNesting = 3_000

	// MaxSourceBytes is the largest JavaScript or TypeScript file parsed. A tree takes about 250 times the memory of
	// its source. Declaration and JSON files are exempt: generated clients are larger, and they hold little code.
	MaxSourceBytes = 10 << 20

	// maxDiagnostics is enough to classify a file that does not parse. Each one is later given a column by measuring
	// its line, which is quadratic for a line of thousands of invalid characters.
	maxDiagnostics = 100
)

type nestingTooDeep struct{}

func (p *Parser) descend() {
	// The caller defers ascend only after this returns.
	if p.nesting >= MaxNesting {
		panic(nestingTooDeep{})
	}
	p.nesting++
}

func (p *Parser) ascend() { p.nesting-- }

// recoverParse replaces the result of a parse that panicked, on purpose (descend) or not: programs parse on goroutines
// of their own, where a panic ends the process.
func recoverParse(file **ast.SourceFile, opts ast.SourceFileParseOptions, scriptKind core.ScriptKind) {
	switch recovered := recover(); recovered.(type) {
	case nil:
	case nestingTooDeep:
		*file = refused(opts, scriptKind, diagnostics.LoadwiseNestingTooDeep, MaxNesting)
	default:
		*file = refused(opts, scriptKind, diagnostics.LoadwiseParserFailed, recovered)
	}
}

func tooLarge(fileName string, sourceText string, scriptKind core.ScriptKind) bool {
	return len(sourceText) > MaxSourceBytes && scriptKind != core.ScriptKindJSON && !tspath.IsDeclarationFileName(fileName)
}

// bounded is file, or its stand-in when the tree is too deep: left-associated chains (`a.b.c`, `a + b + c`) are built
// by loops, so the parser's recursion does not bound them.
func bounded(file *ast.SourceFile, opts ast.SourceFileParseOptions, scriptKind core.ScriptKind) *ast.SourceFile {
	// Every level takes at least one byte of source.
	if len(file.Text()) > MaxNesting && deeperThan(file.AsNode(), MaxNesting) {
		return refused(opts, scriptKind, diagnostics.LoadwiseNestingTooDeep, MaxNesting)
	}
	if all := file.Diagnostics(); len(all) > maxDiagnostics {
		file.SetDiagnostics(all[:maxDiagnostics])
	}
	return file
}

// deeperThan never recurses past limit, so it is safe on any tree.
func deeperThan(root *ast.Node, limit int) bool {
	depth := 0
	var visit func(node *ast.Node) bool
	visit = func(node *ast.Node) bool {
		if depth == limit {
			return true
		}
		depth++
		found := node.ForEachChild(visit)
		depth--
		return found
	}
	return root.ForEachChild(visit)
}

// refused is an empty file that carries the reason as its syntax diagnostic, so every caller treats the file as one
// that does not parse.
func refused(opts ast.SourceFileParseOptions, scriptKind core.ScriptKind, reason *diagnostics.Message, detail any) *ast.SourceFile {
	text := ""
	if scriptKind == core.ScriptKindJSON {
		text = "{}"
	}
	// Never enter recoverParse again. Invalid options (for example, a relative
	// file name) fail even for empty input and must propagate to the caller.
	parser := getParser()
	defer putParser(parser)
	parser.initializeState(opts, text, scriptKind)
	parser.nextToken()
	var file *ast.SourceFile
	if parser.scriptKind == core.ScriptKindJSON {
		file = parser.parseJSONText()
	} else {
		file = parser.parseSourceFileWorker()
	}
	file.SetDiagnostics([]*ast.Diagnostic{ast.NewDiagnostic(file, core.NewTextRange(0, 0), reason, detail)})
	return file
}
