package frontendfrontend

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/tspath"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre"
	"github.com/loadwise-dev/loadwise/engine/internal/rules/perf/frontendjsx"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func parse(t *testing.T, fileName string, text string) *ast.SourceFile {
	t.Helper()
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: fileName, Path: tspath.Path(fileName)}, text, core.GetScriptKindFromFileName(fileName))
}

func text(value string) *string { return &value }

func TestInterpolationExpressions(t *testing.T) {
	got := InterpolationExpressions("a {{ x }} b {{ y }}{{}} {{ z")
	want := []string{" x ", " y ", ""}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := InterpolationExpressions("no braces"); len(got) != 0 {
		t.Fatalf("got %q", got)
	}
}

func TestAngularLocalNames(t *testing.T) {
	got := AngularLocalNames(`<li *ngFor="let item of items" #ref let-row>@for (x of y; track x) as total</li>`)
	for _, name := range []string{"item", "ref", "row", "x", "total"} {
		if !got[name] {
			t.Errorf("missing %q in %v", name, got)
		}
	}
	if got["items"] || len(got) != 5 {
		t.Errorf("unexpected names %v", got)
	}
}

func TestHasTrackByBinding(t *testing.T) {
	cases := map[string]bool{
		"let item of items; trackBy: byId":        true,
		"let item of items; trackBy byId":         true,
		"let item of items":                       false,
		"let trackBy of items":                    false,
		"let item of items; let trackBy = i":      false,
		"let item of items; trackBy (byId)":       true,
		"let item of items; trackBy(byId)":        false,
		"let item of items; x = (a, trackBy (b))": false,
		"let item of items; x = 'trackBy: a'":     false,
		"let item of items.trackBy":               false,
	}
	for expression, want := range cases {
		if got := hasTrackByBinding(expression); got != want {
			t.Errorf("hasTrackByBinding(%q) = %v, want %v", expression, got, want)
		}
	}
}

func TestUntrackedLoops(t *testing.T) {
	template := `<div *ngFor="let a of list"></div>
<div *ngFor='let b of [1, "two", -3.5]'></div>
<div *ngFor="let c of [{ id: 1 }]"></div>
<!-- <p *ngFor="let d of hidden"> -->
<p *ngFor="let e of f; trackBy: g"></p>
<!-- <p *ngFor="let h of open">`
	got, _ := untrackedLoops(template)
	want := []string{"let a of list", "let c of [{ id: 1 }]"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestNgForRequiresAnOpeningTagAttribute(t *testing.T) {
	const examples = `<pre>*ngFor="let row of rows"</pre>
<span title='*ngFor="let row of rows"'></span>
<!-- 📋 <li *ngFor="let row of rows"></li> -->`
	if loops, _ := untrackedLoops(examples); len(loops) != 0 {
		t.Fatalf("reported example text as loops: %q", loops)
	}
	const beforeQuote = examples + `<li [id]="row.id" *ngFor = 'let row of rows`
	const markup = beforeQuote + `'></li>`
	loops, document := untrackedLoops(markup)
	if !slices.Equal(loops, []string{"let row of rows"}) {
		t.Fatalf("got %q, want only the live directive", loops)
	}
	candidate := angularTrackingCandidate(document, loops[0])
	if candidate == nil || candidate.end != tsx.UTF16Len(beforeQuote) {
		t.Fatalf("expected tracking insertion at the original closing quote, got %+v", candidate)
	}
}

func TestScanAttributeSequence(t *testing.T) {
	source := `<div class="a b" id=x disabled data-x = 'y' é="1">`
	position := scanTag(source, 0)
	if position != 4 {
		t.Fatalf("tag ends at %d", position)
	}
	type attributeCase struct {
		name  string
		value *string
	}
	want := []attributeCase{{"class", text("a b")}, {"id", text("x")}, {"disabled", nil}, {"data-x", text("y")}, {"é", text("1")}}
	for _, expected := range want {
		attribute, ok := scanAttribute(source, position)
		if !ok {
			t.Fatalf("no attribute at %d, wanted %q", position, expected.name)
		}
		if attribute.Name != expected.name || (attribute.Value == nil) != (expected.value == nil) || (attribute.Value != nil && *attribute.Value != *expected.value) {
			t.Fatalf("got %+v, want %+v", attribute, expected)
		}
		if source[attribute.Start:attribute.Start+len(attribute.Name)] != attribute.Name {
			t.Fatalf("start of %q is %d", attribute.Name, attribute.Start)
		}
		position = attribute.End
	}
	if _, ok := scanAttribute(source, position); ok {
		t.Fatalf("unexpected attribute at %d", position)
	}
	if !closesOpeningTag(source, position) {
		t.Fatalf("tag should close at %d", position)
	}
}

func TestScanAttributeUnterminatedValue(t *testing.T) {
	source := `<a href="x>`
	attribute, ok := scanAttribute(source, scanTag(source, 0))
	if !ok || attribute.Name != "href" || attribute.Value != nil || attribute.End != len(`<a href`) {
		t.Fatalf("got %+v ok=%v", attribute, ok)
	}
	if closesOpeningTag(source, attribute.End) {
		t.Fatal("an unterminated value must not close the tag")
	}
}

func TestClosesOpeningTagWindow(t *testing.T) {
	if !closesOpeningTag(strings.Repeat(" ", 99)+">", 0) {
		t.Error("99 spaces then > is inside the window")
	}
	if closesOpeningTag(strings.Repeat(" ", 100)+">", 0) {
		t.Error("100 spaces then > is outside the window")
	}
	if !closesOpeningTag("  />", 0) || closesOpeningTag("  /x>", 0) {
		t.Error("self-closing marker handling")
	}
}

func TestLineStartsAndLocate(t *testing.T) {
	source := "a\r\nb\rc\nd é x"
	starts := lineStarts(source)
	if !slices.Equal(starts, []int{0, 3, 5, 7}) {
		t.Fatalf("starts %v", starts)
	}
	offset := strings.Index(source, "x")
	location := locate(source, starts, 1, offset)
	if location.Line != 4 || location.Column != 5 {
		t.Fatalf("got %+v, want line 4 column 5 (UTF-16 units: the two bytes of é are one unit)", location)
	}
}

func TestCallbackEnd(t *testing.T) {
	cases := []struct {
		text  string
		start int
		want  int
	}{
		{"a, b", 0, 1},
		{"(a, b), c", 0, 6},
		{"x) y", 0, 1},
		{"[1, 2] ) z", 0, 7},
		{"abc", 0, 3},
	}
	for _, testCase := range cases {
		if got := callbackEnd(testCase.text, testCase.start); got != testCase.want {
			t.Errorf("callbackEnd(%q, %d) = %d, want %d", testCase.text, testCase.start, got, testCase.want)
		}
	}
}

func TestReadsLoopVariable(t *testing.T) {
	loop := frontendjsx.Attribute{Name: "v-for", Value: text("item in items")}
	cases := map[string]bool{
		"item.paid":                        true,
		"other.item":                       false,
		"other.some(item => item.active)":  false,
		"flag && other.some(x => x.a)":     false,
		"{ item: true }.length":            false,
		"{ item }.length":                  true,
		"'item' === kind":                  false,
		"a.b(item, other.some(item => 1))": true,
		"cache[item.id]":                   true,
	}
	for expression, want := range cases {
		condition := frontendjsx.Attribute{Name: "v-if", Value: text(expression)}
		if got := readsLoopVariable(loop, condition); got != want {
			t.Errorf("readsLoopVariable(%q) = %v, want %v", expression, got, want)
		}
	}
	dollar := frontendjsx.Attribute{Name: "v-for", Value: text("$item in items")}
	for expression, want := range map[string]bool{"$item.id": true, "obj.$item": false, "$item2": false, "other.some($item => $item.id)": false} {
		if got := readsLoopVariable(dollar, frontendjsx.Attribute{Name: "v-if", Value: text(expression)}); got != want {
			t.Errorf("dollar readsLoopVariable(%q) = %v, want %v", expression, got, want)
		}
	}
	destructured := frontendjsx.Attribute{Name: "v-for", Value: text("({ id: key, name = fallback }, index) in rows")}
	for expression, want := range map[string]bool{"key.ok": true, "fallback": false, "index > 1": true, "id": false} {
		condition := frontendjsx.Attribute{Name: "v-if", Value: text(expression)}
		if got := readsLoopVariable(destructured, condition); got != want {
			t.Errorf("destructured readsLoopVariable(%q) = %v, want %v", expression, got, want)
		}
	}
}

func TestWithoutShadowingCallbacksKeepsOffsets(t *testing.T) {
	expression := "other.some(item => item.active) && item.ok"
	got := withoutShadowingCallbacks(expression, "item")
	if len(got) != len(expression) {
		t.Fatalf("length changed: %q", got)
	}
	if strings.Contains(got[:strings.Index(got, ")")], "item") || !strings.HasSuffix(got, ") && item.ok") {
		t.Fatalf("got %q", got)
	}
	if untouched := withoutShadowingCallbacks("a.some(x => item.ok)", "item"); untouched != "a.some(x => item.ok)" {
		t.Fatalf("a callback that does not shadow stays: %q", untouched)
	}
}

func TestExplicitIdentity(t *testing.T) {
	attributes := []frontendjsx.Attribute{{Name: ":id", Value: text(" item.id ")}, {Name: "class"}}
	got := explicitIdentity(attributes, vueIdBindings, "item")
	if got == nil || got.binding != "item.id" || got.property != "id" {
		t.Fatalf("got %+v", got)
	}
	if explicitIdentity(attributes, vueIdBindings, "row") != nil || explicitIdentity(attributes, vueIdBindings, "") != nil {
		t.Fatal("another alias or no alias has no identity")
	}
	twice := append(slices.Clone(attributes), frontendjsx.Attribute{Name: "v-bind:id", Value: text("item.id")})
	if explicitIdentity(twice, vueIdBindings, "item") != nil {
		t.Fatal("two id bindings are ambiguous")
	}
}

func TestVueAliasAndAngularAlias(t *testing.T) {
	for source, want := range map[string]string{"item in items": "item", "(row, index) in rows": "row", " x of xs": "x"} {
		match := vueAlias.Exec(source)
		if match == nil {
			t.Fatalf("no match for %q", source)
		}
		alias, hasAlias := match.Group(1)
		if !hasAlias {
			alias, _ = match.Group(2)
		}
		if alias != want {
			t.Errorf("alias of %q = %q, want %q", source, alias, want)
		}
	}
	if vueAlias.Exec("{ a } in rows") != nil {
		t.Error("destructuring is not a plain alias")
	}
	match := angularAlias.Exec("let hero of heroes; trackBy: x")
	if match == nil || match.Groups[1] != "hero" || match.Groups[2] != "heroes" {
		t.Fatalf("angular alias %+v", match)
	}
	if angularAlias.Exec("let hero of heroes | async") != nil {
		t.Error("a pipe is not a plain list name")
	}
}

func TestIsAbsoluteInEitherFlavor(t *testing.T) {
	for url, want := range map[string]bool{
		"a/b.html": false, "./a.html": false, "../a.html": false, "/etc/a.html": true,
		`\\server\share\a.html`: true, `C:\a.html`: true, "c:/a.html": true, "C:a.html": false,
	} {
		if got := isAbsoluteInEitherFlavor(url); got != want {
			t.Errorf("isAbsoluteInEitherFlavor(%q) = %v, want %v", url, got, want)
		}
	}
}

func TestHasExport(t *testing.T) {
	source := parse(t, "/pkg/index.ts", `export { a, b as c } from './x';
export default foo;
export function run() {}
export class Widget {}
export const first = 1, second = 2;
const hidden = 3;
export type { Only } from './y';
`)
	for name, want := range map[string]bool{
		"a": true, "c": true, "b": false, "default": true, "run": true, "Widget": true,
		"first": true, "second": true, "hidden": false,
		// hasExport of the TS does not look at `type` on the declaration or on the specifier.
		"Only": true,
	} {
		if got := hasExport(source, name); got != want {
			t.Errorf("hasExport(%q) = %v, want %v", name, got, want)
		}
	}
	equals := parse(t, "/pkg/cjs.ts", "export = thing;")
	if hasExport(equals, "default") {
		t.Error("export = is not a default export")
	}
}

func TestEffectiveRuntimeExport(t *testing.T) {
	barrel := parse(t, "/pkg/index.js", `export { debounce } from './debounce.js';
export { default as throttle } from './throttle.js';
export * from './all.js';
`)
	reexports := tsx.Statements(barrel.AsNode())
	if entry := effectiveRuntimeExport(reexports, "debounce", "debounce"); entry != reexports[0] {
		t.Error("a direct named export wins")
	}
	if entry := effectiveRuntimeExport(reexports, "throttle", "default"); entry != reexports[1] {
		t.Error("`default as throttle` exports the default binding under the imported name")
	}
	if entry := effectiveRuntimeExport(reexports, "throttle", "throttle"); entry != nil {
		t.Error("`default as throttle` does not export `throttle` itself")
	}
	if entry := effectiveRuntimeExport(reexports, "other", "other"); entry != reexports[2] {
		t.Error("a lone star supplies the rest")
	}
	if entry := effectiveRuntimeExport(reexports, "other", "default"); entry != nil {
		t.Error("a star cannot supply a renamed binding")
	}
	twoStars := parse(t, "/pkg/stars.js", "export * from './a.js'; export * from './b.js';")
	if entry := effectiveRuntimeExport(tsx.Statements(twoStars.AsNode()), "x", "x"); entry != nil {
		t.Error("two stars are ambiguous")
	}
}

func TestPatterns(t *testing.T) {
	if !jsre.MustCompile(`a$`, "").Test("xa") || jsre.MustCompile(`a$`, "").Test("a\n") {
		t.Error("`$` must only match at the very end, as in JavaScript")
	}
	if got := CONTROL_CHARACTERS.Replace("a\tb\x00c", func(*jsre.Match) string { return " " }); got != "a b c" {
		t.Errorf("control characters, got %q", got)
	}
}
