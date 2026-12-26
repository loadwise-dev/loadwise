// Package testprogram builds in-memory TypeScript programs for tests that call one engine function on a node, the way
// the TypeScript tests did with their virtual projects.
package testprogram

import (
	"path"
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/checker"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/scanner"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// Root is where the files of a test project live.
const Root = "/project"

// Project is a built program with its checker, tracked as the engine tracks the programs it analyzes.
type Project struct {
	Program *compiler.Program
	Checker *checker.Checker
	FS      vfs.FS
	// Engine is the tracked program, whose Scan a test can replace to share scan state between projects.
	Engine *rule.Program
}

// New builds the program of the files, whose names are relative to Root. Every script outside node_modules is a root
// file, and @types/node is loaded when the files hold it, as the TypeScript test helpers did.
func New(t testing.TB, files map[string]string, adjust ...func(*core.CompilerOptions)) *Project {
	t.Helper()
	contents := map[string]string{}
	roots := []string{}
	types := []string{}
	for name, text := range files {
		absolute := path.Join(Root, name)
		contents[absolute] = text
		if strings.Contains(name, "node_modules/@types/node/") {
			types = []string{"node"}
		}
		extension := path.Ext(name)
		if !strings.Contains(name, "node_modules/") && slices.Contains([]string{".ts", ".tsx", ".js", ".jsx"}, extension) {
			roots = append(roots, absolute)
		}
	}
	slices.Sort(roots)
	options := &core.CompilerOptions{
		Target: core.ScriptTargetES2022, Module: core.ModuleKindNodeNext,
		ModuleResolution: core.ModuleResolutionKindNodeNext, Strict: core.TSTrue, AllowJs: core.TSTrue,
		SkipLibCheck: core.TSTrue, Types: types, Lib: []string{"lib.es2022.d.ts"},
	}
	for _, change := range adjust {
		change(options)
	}
	fileSystem := bundled.WrapFS(vfstest.FromMap(contents, true))
	program := compiler.NewProgram(compiler.ProgramOptions{
		Config: tsoptions.NewParsedCommandLine(options, roots,
			tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: Root}),
		Host:           compiler.NewCompilerHost(Root, fileSystem, bundled.LibPath(), nil, nil),
		SingleThreaded: core.TSTrue,
	})
	program.BindSourceFiles()
	typeChecker, release := program.GetTypeChecker(t.Context())
	t.Cleanup(release)
	tracked := &rule.Program{TS: program, Checker: typeChecker, Options: options, FS: fileSystem, Scan: &rule.Scan{CurrentDirectory: Root, FS: fileSystem}}
	t.Cleanup(tracked.Track())
	return &Project{Program: program, Checker: typeChecker, FS: fileSystem, Engine: tracked}
}

// File is the source file of the given name below Root.
func (p *Project) File(t testing.TB, name string) *ast.SourceFile {
	t.Helper()
	sourceFile := p.Program.GetSourceFile(path.Join(Root, name))
	if sourceFile == nil {
		t.Fatalf("no source file %s", name)
	}
	return sourceFile
}

// Find is the first node of the file, in source order, that accept takes.
func Find(sourceFile *ast.SourceFile, accept func(*ast.Node) bool) *ast.Node {
	var found *ast.Node
	tsx.ForEachDescendant(sourceFile.AsNode(), func(node *ast.Node) {
		if found == nil && accept(node) {
			found = node
		}
	})
	return found
}

// Text is the node's source text without leading trivia, which is node.getText() in TypeScript.
func Text(sourceFile *ast.SourceFile, node *ast.Node) string {
	return sourceFile.Text()[scanner.SkipTrivia(sourceFile.Text(), node.Pos()):node.End()]
}

// NodeAt is the first node that starts and ends at the offsets of a recorded TypeScript node. The offsets are UTF-16 in
// TypeScript and bytes here, which agree for ASCII sources.
func NodeAt(sourceFile *ast.SourceFile, start int, end int, accept func(*ast.Node) bool) *ast.Node {
	return Find(sourceFile, func(node *ast.Node) bool {
		return node.End() == end && scanner.SkipTrivia(sourceFile.Text(), node.Pos()) == start && accept(node)
	})
}

// SinkArgument is the first argument of the first call to the function of that name.
func SinkArgument(t testing.TB, sourceFile *ast.SourceFile, name string) *ast.Node {
	t.Helper()
	call := Find(sourceFile, func(node *ast.Node) bool {
		return ast.IsCallExpression(node) && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == name &&
			len(node.Arguments()) > 0
	})
	if call == nil {
		t.Fatalf("no %s() call in the fixture", name)
	}
	return call.Arguments()[0]
}
