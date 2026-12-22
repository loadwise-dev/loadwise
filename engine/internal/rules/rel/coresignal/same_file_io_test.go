package coresignal

import (
	"slices"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit/astkit"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
)

func TestSameFileStreamDestinations(t *testing.T) {
	const filename = "/streams.ts"
	const source = `import { createReadStream, createWriteStream } from "node:fs";
import { pipeline } from "node:stream";
import { pipeline as pipeAsync } from "node:stream/promises";
const path = "data", copy = path, options = { signal };
const input = createReadStream(copy, "utf8");
pipeline(input, through, createWriteStream(path), done);
pipeAsync([createReadStream(path), through, createWriteStream(copy)], options);
pipeAsync(createReadStream(path), createWriteStream("data"), options);
pipeAsync(createReadStream(path), createWriteStream("other"));
input.pipe(createWriteStream(path, {flags: "a"}));
pipeline([input, ...through, createWriteStream(copy)], done);
function deferred() { input.pipe(createWriteStream(copy)); }
createReadStream(path).pipe(through).pipe(createWriteStream(copy));`
	context := signalTestContext(t, filename, source)
	var lines []int
	for _, finding := range CheckSameFileStreams(context, filename) {
		lines = append(lines, finding.Line())
	}
	if want := []int{6, 7, 8, 13}; !slices.Equal(lines, want) {
		t.Errorf("same-file stream lines = %v, want %v", lines, want)
	}
}

func streamExpression(text string) *ast.Node {
	file := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/stream.ts", Path: "/stream.ts"}, "inspect("+text+")", core.ScriptKindTS)
	return astkit.Argument(file.Statements.Nodes[0].Expression(), 0)
}

func TestTruncatingStream(test *testing.T) {
	cases := []struct {
		options string
		want    bool
	}{
		{"", true},
		{"{flags:'a',flags:'w+',fd:null,start:9_007_199_254_740_991}", true},
		{"{flags:'w',flags:'a'}", false},
		{"{start:9007199254740992}", false},
		{"{start:0.25}", false},
		{"{start:0.25,start:0}", true},
		{"{start:-1}", false},
		{"{fd:1}", false},
		{"{fd:1,fd:null}", true},
		{"{encoding:'utf8',flags:mode}", false},
		{"{...options,flags:'w'}", false},
		{"{unknownOption:true}", false},
	}
	for _, item := range cases {
		if got := truncatingStream(streamExpression(item.options)); got != item.want {
			test.Errorf("truncatingStream(%q) = %v, want %v", item.options, got, item.want)
		}
	}
}

func TestUsesDefaultReadPath(test *testing.T) {
	for _, input := range []string{"", "'UTF-8'", "'uCs-2'", "'base64URL'", "'binary'", "{encoding:null}", "{encoding:`Utf-16le`}"} {
		if !usesDefaultReadPath(streamExpression(input)) {
			test.Errorf("rejected %q", input)
		}
	}
	for _, input := range []string{"''", "'UTF16'", "'latin-1'", "{encoding:' binary'}", "{encoding:'hex',fd:0}", "{encoding:alias}"} {
		if usesDefaultReadPath(streamExpression(input)) {
			test.Errorf("accepted %q", input)
		}
	}
}

func TestStreamPairPipeChain(test *testing.T) {
	call := streamExpression("reader.pipe(transform)['pipe'](writer)")
	source, destination := streamPair(call, nil)
	if source == nil || firstPipeSource(source).Text() != "reader" || destination.Text() != "writer" {
		test.Fatal("expected first reader and final writer")
	}
	for _, input := range []string{"reader.pipe(transform,opts)", "reader.pipe(...items)"} {
		expression := streamExpression(input)
		if firstPipeSource(expression) != expression {
			test.Errorf("unexpectedly followed %s", input)
		}
	}
}
