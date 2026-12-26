package rel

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
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parseTestFile(t *testing.T, name, text string) *sitefix.File {
	t.Helper()
	kind := core.GetScriptKindFromFileName(name)
	source := parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/" + name, Path: tspath.Path("/" + name)}, text, kind)
	return sitefix.NewFile(name, "/"+name, text, source)
}

func applyEdit(text string, edit sitefix.Edit) string {
	return text[:edit.Start] + edit.NewText + text[edit.End:]
}

// causePlanFinding is a finding with the plan the checker attaches: offsets in UTF-16 units.
func causePlanFinding(source string, start int, end int, text string) *jsv.Object {
	edit := jsv.NewObject()
	edit.Set("start", float64(start))
	edit.Set("end", float64(end))
	edit.Set("text", text)
	plan := jsv.NewObject()
	plan.Set("source", source)
	plan.Set("edit", edit)
	finding := jsv.NewObject()
	finding.SetSymbol("errorCause", plan)
	return finding
}

func TestErrorCauseFixReadsPlanOffsetsAsUTF16(t *testing.T) {
	text := "// caf\u00e9 \U0001F600\ntry { f(); } catch (e) { throw new Error('\u00e9chec'); }"
	want := "// caf\u00e9 \U0001F600\ntry { f(); } catch (e) { throw new Error('\u00e9chec', { cause: e }); }"
	file := parseTestFile(t, "test.ts", text)
	end := tsx.UTF16Len(text[:len(text)-len("); }")])
	result := errorCauseFix(sitefix.Input{Finding: causePlanFinding(text, end, end, ", { cause: e }"), File: file})
	if result == nil || !result.RequiresReview || result.Note != errorCauseNote || len(result.Edits) != 1 {
		t.Fatalf("unexpected result: %+v", result)
	}
	if got := applyEdit(text, result.Edits[0]); got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestErrorCauseFixNeedsAPlanForThisText(t *testing.T) {
	file := parseTestFile(t, "test.ts", "throw 1;")
	if result := errorCauseFix(sitefix.Input{Finding: jsv.NewObject(), File: file}); result != nil {
		t.Fatalf("fix without a plan: %+v", result)
	}
	if result := errorCauseFix(sitefix.Input{Finding: causePlanFinding("throw 2;", 0, 0, "x"), File: file}); result != nil {
		t.Fatalf("fix from a plan for other text: %+v", result)
	}
}

func TestThrowStringFixCarriesTheProjectSnapshot(t *testing.T) {
	text := "// caf\u00e9\nthrow 'boom';"
	want := "// caf\u00e9\nthrow new Error('boom');"
	start := tsx.UTF16Len(text[:strings.Index(text, "'boom'")])
	member := func(key string, value any) jsv.Member { return jsv.Member{Key: key, Value: value} }
	finding := jsv.NewObject(member("file", "src/a.ts"))
	finding.SetSymbol("throwString", jsv.NewObject(
		member("source", jsv.NewObject(member("text", text), member("fileName", "/app/src/a.ts"))),
		member("snapshot", jsv.NewObject(
			member("files", []any{"/app/src/a.ts", "/app/b.ts"}),
			member("hash", "files-hash"),
			member("membership", jsv.NewObject(member("root", "/app"), member("hash", "root-hash"))))),
		member("edit", jsv.NewObject(member("start", float64(start)), member("end", float64(start+len("'boom'"))),
			member("text", "new Error('boom')")))))
	builder := ThrowStringFix(func(file string) string { return strings.TrimPrefix(strings.TrimPrefix(file, "/app"), "/") })
	input := sitefix.Input{Finding: finding, File: parseTestFile(t, "a.ts", text)}
	result := builder(input)
	if result == nil || !result.RequiresReview || applyEdit(text, result.Edits[0]) != want {
		t.Fatalf("unexpected result: %+v", result)
	}
	membership := result.SourceSnapshot.Object("membership")
	files, _ := result.SourceSnapshot.Get("files").([]any)
	if membership.Str("root") != "." || membership.Str("hash") != "root-hash" ||
		result.SourceSnapshot.Str("hash") != "files-hash" || !slices.Equal(files, []any{"src/a.ts", "b.ts"}) {
		t.Fatalf("unexpected snapshot: %+v %v", membership, files)
	}
	input.File = parseTestFile(t, "a.ts", "throw 'other';")
	if stale := builder(input); stale != nil {
		t.Fatalf("fix from a plan for other text: %+v", stale)
	}
}
