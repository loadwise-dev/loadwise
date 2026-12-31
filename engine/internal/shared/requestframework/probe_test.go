package requestframework

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/rule"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/bundled"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/compiler"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tsoptions"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

const probeRoot = "/repo"

// probeFiles reads testdata/probe into an in-memory tree rooted at /repo.
func probeFiles(t *testing.T) (files map[string]string, sources []string) {
	t.Helper()
	files = map[string]string{}
	base := filepath.Join("testdata", "probe")
	err := filepath.WalkDir(base, func(path string, entry fs.DirEntry, walkError error) error {
		if walkError != nil || entry.IsDir() {
			return walkError
		}
		text, readError := os.ReadFile(path)
		if readError != nil {
			return readError
		}
		relative, _ := filepath.Rel(base, path)
		// The packages live in testdata/probe/packages because the repository ignores any folder named node_modules.
		name := probeRoot + "/" + strings.Replace(filepath.ToSlash(relative), "packages/", "node_modules/", 1)
		files[name] = string(text)
		if strings.HasPrefix(filepath.ToSlash(relative), "src/") {
			sources = append(sources, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(sources)
	return files, sources
}

// TestProbeAgainstTypeScript replays the Redis read-modify-write and Nest route-prefix helpers on a project and
// compares them with what the TypeScript implementation answered (testdata/js-expected.txt).
func TestProbeAgainstTypeScript(t *testing.T) {
	files, sources := probeFiles(t)
	fileSystem := bundled.WrapFS(vfstest.FromMap(files, true))
	host := compiler.NewCompilerHost(probeRoot, fileSystem, bundled.LibPath(), nil, nil)
	options := &core.CompilerOptions{
		Target:                 core.ScriptTargetES2022,
		Module:                 core.ModuleKindESNext,
		ModuleResolution:       core.ModuleResolutionKindBundler,
		Strict:                 core.TSTrue,
		SkipLibCheck:           core.TSTrue,
		ExperimentalDecorators: core.TSTrue,
		NoEmit:                 core.TSTrue,
		Types:                  []string{},
	}
	commandLine := tsoptions.NewParsedCommandLine(options, sources, tspath.ComparePathsOptions{UseCaseSensitiveFileNames: true, CurrentDirectory: probeRoot})
	program := compiler.NewProgram(compiler.ProgramOptions{Config: commandLine, Host: host, SingleThreaded: core.TSTrue})
	typeChecker, release := program.GetTypeChecker(context.Background())
	tracked := &rule.Program{TS: program, Checker: typeChecker}
	t.Cleanup(tracked.Track())
	t.Cleanup(release)

	var got []string
	for _, source := range sources {
		file := program.GetSourceFile(source)
		if file == nil {
			t.Fatalf("missing source file %s", source)
		}
		text := file.Text()
		base := filepath.Base(source)
		locate := func(node *ast.Node) string {
			start := tsx.Start(file, node)
			line := strings.Count(text[:start], "\n") + 1
			return fmt.Sprintf("%d:%d", line, start-strings.LastIndex(text[:start], "\n"))
		}
		isLoop := func(node *ast.Node) bool {
			return node.Kind == ast.KindForStatement || node.Kind == ast.KindForOfStatement || node.Kind == ast.KindForInStatement ||
				node.Kind == ast.KindWhileStatement || node.Kind == ast.KindDoStatement
		}
		var visit func(node *ast.Node)
		visit = func(node *ast.Node) {
			if ast.IsCallExpression(node) {
				where := base + ":" + locate(node)
				if ast.IsPropertyAccessExpression(node.Expression()) {
					callee := node.Expression()
					switch callee.Name().Text() {
					case "set", "hset":
						got = append(got, fmt.Sprintf("redis %s %v", where, IsRedisReadModifyWrite(node, typeChecker)))
					case "register":
						var mounted []string
						for _, entry := range NestMountedControllers(node, typeChecker) {
							mounted = append(mounted, entry.Controller.Name().Text()+"@"+entry.Prefix)
						}
						got = append(got, fmt.Sprintf("nest %s [%s]", where, strings.Join(mounted, ",")))
					}
					handler := tsx.FindAncestor(tsx.Parent(node), ast.IsFunctionLike)
					if base == "emitters.ts" && handler != nil {
						got = append(got, fmt.Sprintf("emitter %s %v", where, IsRequestLocalEmitter(callee, handler, typeChecker)))
					}
					if base == "streams.ts" && handler != nil {
						got = append(got, fmt.Sprintf("stream %s %v", where, IsRequestOwnedStreamCall(callee, node, handler, typeChecker)))
					}
					if base == "hooks.ts" {
						if hook := EnclosingHookCallback(node, typeChecker); hook == nil {
							got = append(got, fmt.Sprintf("hook %s none", where))
						} else {
							got = append(got, fmt.Sprintf("hook %s at=%s vue=%v disposer=%v stored=%v local=%v", where, locate(hook),
								RemovesVueRefListener(node, hook, typeChecker), UsesHookDisposer(node, hook, typeChecker),
								RemovesStoredSubscription(node, hook, typeChecker), IsNonEscapingLocalTarget(callee, hook, typeChecker)))
						}
					}
					if base == "fresh.ts" {
						loop := tsx.FindAncestor(tsx.Parent(node), isLoop)
						if ast.IsPropertyAccessExpression(callee.Expression()) && loop != nil {
							got = append(got, fmt.Sprintf("socket %s %v", where, IsFreshLoopSocket(callee.Expression(), node, loop, typeChecker)))
						}
						if ast.IsIdentifier(callee.Expression()) {
							got = append(got, fmt.Sprintf("mapped %s %v", where, IsFreshMappedElement(callee.Expression(), node, typeChecker)))
						}
					}
				}
				if base == "claims.ts" && ast.IsIdentifier(node.Expression()) && node.Expression().Text() == "claim" {
					var field *string
					if arguments := node.Arguments(); len(arguments) > 1 && ast.IsStringLiteral(arguments[1]) {
						text := arguments[1].Text()
						field = &text
					}
					got = append(got, fmt.Sprintf("claim %s %v", where, ClaimKeyDerivesFromRequest(node.Arguments()[0], field, typeChecker, nil)))
				}
			}
			tsx.ForEachChild(node, visit)
		}
		visit(file.AsNode())
	}
	expectedText, err := os.ReadFile(filepath.Join("testdata", "js-expected.txt"))
	if err != nil {
		t.Fatal(err)
	}
	expected := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(expectedText), "\r\n", "\n")), "\n")
	sort.Strings(expected)
	sort.Strings(got)
	t.Logf("%d answers compared", len(got))
	if strings.Join(got, "\n") != strings.Join(expected, "\n") {
		t.Errorf("Go answers differ from TypeScript.\nGo:\n%s\nTypeScript:\n%s", strings.Join(got, "\n"), strings.Join(expected, "\n"))
	}
}
