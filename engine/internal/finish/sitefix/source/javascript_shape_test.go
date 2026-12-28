package source

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/finish/jsv"
	"github.com/loadwise-dev/loadwise/engine/internal/finish/sitefix"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/vfs/vfstest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

// inputAt points at the innermost node that starts where marker first occurs in text.
func inputAt(t *testing.T, name string, text string, marker string) sitefix.Input {
	t.Helper()
	options := ast.SourceFileParseOptions{FileName: name, Path: tspath.Path(name)}
	source := parser.ParseSourceFile(options, text, core.GetScriptKindFromFileName(name))
	at := strings.Index(text, marker)
	var found *ast.Node
	tsx.ForEachDescendant(source.AsNode(), func(node *ast.Node) {
		if tsx.Start(source, node) == at {
			found = node
		}
	})
	if at < 0 || found == nil {
		t.Fatalf("no node at %q", marker)
	}
	return sitefix.Input{Finding: jsv.NewObject(), Node: found, File: sitefix.NewFile(name, name, text, source)}
}

func applied(input sitefix.Input, result *sitefix.Result) string {
	if result == nil {
		return "no fix"
	}
	edits := slices.Clone(result.Edits)
	slices.SortStableFunc(edits, func(left, right sitefix.Edit) int { return right.Start - left.Start })
	text := input.File.Text
	for _, edit := range edits {
		text = text[:edit.Start] + edit.NewText + text[edit.End:]
	}
	return text
}

func TestFixesReadThroughJSDocCasts(t *testing.T) {
	cases := []struct {
		name, text, marker string
		builder            sitefix.Builder
		want               string
	}{
		{"loop copy", "function f(xs) {\n  let all = [];\n  for (const x of xs) all = /** @type {any[]} */ ([...all, x]);\n  return all;\n}\n",
			"...all", loopCopyFix,
			"function f(xs) {\n  let all = [];\n  for (const x of xs) all.push(x);\n  return all;\n}\n"},
		{"return with a type tag", "async function f() {\n  try {\n    /** @type {any} */\n    return load();\n  } catch (error) {\n    log(error);\n  }\n}\n",
			"load", returnAwaitFix,
			"async function f() {\n  try {\n    /** @type {any} */\n    return await load();\n  } catch (error) {\n    log(error);\n  }\n}\n"},
		{"optional JSDoc parameter", "app.get('/x', /** @param {any=} [res] */ async (req, res) => {\n  await load(res);\n});\n",
			"async", asyncRouteFix,
			"app.get('/x', /** @param {any=} [res] */ async (req, res, next) => {\n  try {\n    await load(res);\n  } catch (error) {\n    next(error);\n  }\n});\n"},
		{"cast listener", "emitter.on('x', /** @type {any} */ (async () => {\n  load();\n}));\n", "load", awaitFloatingCall, "no fix"},
		{"declared types", "async function f() {\n  /** @type {any} */\n  const a = await one();\n  const b = await two();\n}\n",
			"two", knownReadsFix,
			"async function f() {\n  /** @type {any} */\n  const [a, b] = await Promise.all([one(), two()]);\n}\n"},
		{"cast arrow body", "const f = async () => /** @type {any} */ ({\n  a: await one(),\n  n: 1,\n  b: await two(),\n});\n",
			"one", serialLiteralBuilder(nil),
			"const f = async () => /** @type {any} */ {\n  const [a, b] = await Promise.all([one(), two()]);\n  return {\n    a,\n    n: 1,\n    b,\n  };\n};\n"},
	}
	for _, each := range cases {
		t.Run(each.name, func(t *testing.T) {
			input := inputAt(t, "/app/a.js", each.text, each.marker)
			if got := applied(input, each.builder(input)); got != each.want {
				t.Fatalf("got:\n%s\nwant:\n%s", got, each.want)
			}
		})
	}
}

func TestFloatingCallNameSkipsAssertions(t *testing.T) {
	input := inputAt(t, "/app/a.ts", "async function f() {\n  notify!();\n}\n", "notify")
	if result := awaitFloatingCall(input); result == nil || !strings.Contains(result.Note, "run in the background") {
		t.Fatalf("got %+v", result)
	}
}

func TestHoistedNamesFollowTheFileNames(t *testing.T) {
	// `loadResult2` is taken in the file, so the second slot restarts from that name.
	text := "const loadResult2 = 0;\nasync function f() {\n  use([await load(1), 2, await load(2)]);\n}\n"
	input := inputAt(t, "/app/a.ts", text, "load(1)")
	want := "const [loadResult, loadResult22] = await Promise.all([load(1), load(2)]);"
	if got := applied(input, serialLiteralBuilder(nil)(input)); !strings.Contains(got, want) {
		t.Fatalf("got:\n%s", got)
	}
}

func TestSerialLiteralJudgesTestsBelowTheProject(t *testing.T) {
	text := "async function f() {\n  return { a: await one(), b: await two() };\n}\n"
	fileSystem := vfstest.FromMap(map[string]string{
		"/home/tests/app/package.json":       "{}",
		"/home/tests/app/src/a.ts":           text,
		"/home/tests/app/src/__tests__/a.ts": text,
	}, true)
	builder := serialLiteralBuilder(fileSystem)
	if builder(inputAt(t, "/home/tests/app/src/a.ts", text, "one")) == nil {
		t.Error("a folder above the project must not make the file a test")
	}
	if builder(inputAt(t, "/home/tests/app/src/__tests__/a.ts", text, "one")) != nil {
		t.Error("a test file gets no fix")
	}
}
