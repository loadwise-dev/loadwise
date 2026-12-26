package coresignal

import (
	"fmt"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestWritableFlags(t *testing.T) {
	for _, flags := range []string{"a", "ax", "a+", "ax+", "w", "wx", "w+", "wx+", "r+"} {
		if !writableFlags.Test(flags) {
			t.Errorf("expected writable flags %q", flags)
		}
	}
	for _, flags := range []string{"", "r", "rx+", "xw", "wa", "W", "w+x", "w\n", " a"} {
		if writableFlags.Test(flags) {
			t.Errorf("unexpected writable flags %q", flags)
		}
	}
}

func parseWriteStatement(source string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/write.ts", Path: "/write.ts"}, source, core.ScriptKindTS)
	return file.Statements.Nodes[0]
}

func TestByteRange(t *testing.T) {
	for _, test := range []struct {
		args string
		want bool
	}{
		{"", true}, {"0", true}, {"0, 1, null", true}, {"0, (0), 2", false},
		{"0, 0x20, 0", true}, {"0, 1, 2, 3", false}, {"1.2", false},
		{"9007199254740991", true}, {"9007199254740992", false}, {"1e400", false},
		{"-0", false}, {"0, -2", false}, {"0, 1, -1", false}, {"...args", false},
	} {
		call := parseWriteStatement("write(" + test.args + ");").Expression()
		if got := isByteRange(tsx.Arguments(call), nil); got != test.want {
			t.Errorf("isByteRange(%s) = %v, want %v", test.args, got, test.want)
		}
	}
}

func TestLoopChunkSource(t *testing.T) {
	for _, test := range []struct {
		chunk string
		want  bool
	}{
		{"next()", true}, {"chunks[index]", true}, {"chunks[0]", false}, {"chunks[(0)]", true}, {"42", false},
	} {
		loop := parseWriteStatement("for (;;) write(" + test.chunk + ");")
		statement := loop.Statement()
		chunk := tsx.Arguments(statement.Expression())[0]
		if got := isLoopChunk(statement, chunk, &writeDispatch{context: &rule.Context{}}, nil); got != test.want {
			t.Errorf("isLoopChunk(%s) = %v, want %v", test.chunk, got, test.want)
		}
	}
}

func TestByteBufferBases(t *testing.T) {
	const filename = "/write.ts"
	var source strings.Builder
	var bases []string
	for index := 0; index < maxBufferBaseEdges; index++ {
		name := fmt.Sprintf("Base%d", index)
		fmt.Fprintf(&source, "interface %s {}\n", name)
		bases = append(bases, name)
	}
	fmt.Fprintf(&source, "interface Wide extends %s, Uint8Array {}\n", strings.Join(bases, ", "))
	source.WriteString("interface Bytes<T> extends Uint8Array { tag: T }\n")
	source.WriteString("declare const generic: Bytes<string>, wide: Wide; generic; wide;")
	options := &core.CompilerOptions{}
	files := vfstest.FromMap(map[string]string{
		filename: source.String(),
		"/" + tsoptions.GetDefaultLibFileName(options): "interface Uint8Array {}",
	}, true)
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config:         tsoptions.NewParsedCommandLine(options, []string{filename}, tspath.ComparePathsOptions{CurrentDirectory: "/"}),
		Host:           compiler.NewCompilerHost("/", files, "/", nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	defer release()
	context := &rule.Context{Checker: typeChecker, Program: &rule.Program{TS: program, Options: options}}
	statements := program.GetSourceFile(filename).Statements.Nodes
	for index, want := range []bool{true, false} {
		identifier := statements[len(statements)-2+index].Expression()
		if got := byteBuffer(typeChecker.GetTypeAtLocation(identifier), context); got != want {
			t.Errorf("byteBuffer(%s) = %v, want %v", identifier.Text(), got, want)
		}
	}
}
