package ormcartesian2

import (
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/shared/sharedmisc"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseDrainSource(text string) *ast.Node {
	const path = "/drain.ts"
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: path, Path: path}, text, core.ScriptKindTS).AsNode()
}

func TestDrainedLength(t *testing.T) {
	for _, test := range []struct {
		condition string
		want      bool
	}{
		{"(queue.length)", true},
		{"queue.length > 0", true},
		{"0 < (queue.length as number)", true},
		{"1 <= queue.length", true},
		{"queue.length >= 1.0", true},
		{"0x0 !== queue.length", true},
		{"0 != queue.length", true},
		{"0 > queue.length", false},
		{"queue.length >= 0", false},
		{"queue.length > 1", false},
		{"queue.length && active", false},
	} {
		length := drainedLength(tsx.Statements(parseDrainSource(test.condition))[0].Expression())
		if (length != nil) != test.want || length != nil && (!ast.IsPropertyAccessExpression(length) || length.Name().Text() != "length") {
			t.Errorf("drainedLength(%q) expected length = %t", test.condition, test.want)
		}
	}
}

func TestDrainLiteralInteger(t *testing.T) {
	for _, test := range []struct {
		text  string
		want  float64
		valid bool
	}{
		{"(0x10 as number)", 16, true},
		{"1_000", 1000, true},
		{"9007199254740991", 9007199254740991, true},
		{"9007199254740992", 0, false},
		{"1.0001", 0, false},
		{"-1", 0, false},
		{"1e400", 0, false},
	} {
		number, valid := literalInteger(tsx.Statements(parseDrainSource(test.text))[0].Expression())
		if valid != test.valid || valid && number != test.want {
			t.Errorf("literalInteger(%q) = %v, %v", test.text, number, valid)
		}
	}
}

func TestDrainReferencesStopAtScopeBoundary(t *testing.T) {
	source := parseDrainSource("index; {index; index;} {index; index; index;} index;")
	references, _ := sharedmisc.IdentifiersByName(source).Get("index")
	statements := tsx.Statements(source)
	if firstReferenceInScope(references, statements[1]) != 1 || hasAdditionalCounterReference(references, statements[1]) {
		t.Fatal("references outside first block affected its count")
	}
	if firstReferenceInScope(references, statements[2]) != 3 || !hasAdditionalCounterReference(references, statements[2]) {
		t.Fatal("missed the third reference inside the second block")
	}
}

func TestDrainCounterGuardOrderAndBounds(t *testing.T) {
	cases := []struct {
		body       string
		shiftIndex int
		bounded    bool
	}{
		{"if (++i >= 9) break; queue.shift();", 1, true},
		{"queue.shift(); if (++i >= 9) break;", 0, false},
		{"queue.shift(); if (++i > 7) break;", 0, true},
		{"queue.shift(); if (i++ > 7) break;", 0, false},
		{"if (i++ === 8) { break; } queue.shift();", 1, true},
		{"if (++i === 0) break; queue.shift();", 1, false},
		{"queue.shift(); if (++i >= 2) break; i = 0;", 0, false},
		{"queue.shift(); work(); if (++i >= 2) break;", 0, false},
		{"queue.shift(); if (++i >= 2) break outer;", 0, false},
	}
	var source strings.Builder
	for _, test := range cases {
		source.WriteString("{ let i = 0; while (queue.length) { " + test.body + " } }\n")
	}
	const path = "/repo/drains.ts"
	fileSystem := vfstest.FromMap(map[string]string{path: source.String()}, true)
	host := compiler.NewCompilerHost("/repo", fileSystem, "/lib", nil, nil)
	options := &core.CompilerOptions{NoLib: core.TSTrue}
	config := tsoptions.NewParsedCommandLine(options, []string{path}, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: "/repo"})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: config, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	context := rule.NewContext(nil, &rule.Program{TS: program, Checker: typeChecker, Options: options, FS: fileSystem}, program.GetSourceFile(path), "perf")
	for index, block := range tsx.Statements(context.File.AsNode()) {
		test := cases[index]
		owner := tsx.Statements(block)[1]
		body := drainBody(context, owner)
		if bounded := hasSmallCounterGuard(context, body.statements, test.shiftIndex, owner); bounded != test.bounded {
			t.Errorf("hasSmallCounterGuard(%q) = %v, want %v", test.body, bounded, test.bounded)
		}
	}
}
