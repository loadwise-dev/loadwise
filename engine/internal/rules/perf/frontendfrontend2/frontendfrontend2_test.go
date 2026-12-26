package frontendfrontend2

import (
	"slices"
	"strings"
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jsre/jsretest"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/core"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/parser"
	"github.com/loadwise-dev/loadwise/engine/internal/tsx"
)

func TestIndexTrackedLoopsLinearInBlockCount(t *testing.T) {
	const header = "item of items; track $index"
	const loop = "@for (" + header + ") { <input> }"
	const depth = 50_000
	text := strings.Repeat("@if (open) {", depth) + "😀{{ '}' }} " + loop + strings.Repeat("}", depth)
	jsretest.FinishesSoon(t, func() {
		if got := indexTrackedLoops(text); !slices.Equal(got, []string{header}) {
			t.Errorf("nested blocks: got %q", got)
		}
	})
}

func TestIndexTrackedLoopsReportsStatefulRowsOnly(t *testing.T) {
	template := `
		@for (item of items; track $index) { <input [(ngModel)]="item.name"> }
		@for (row of rows; track $index) { <span>{{ row.name }}</span> }
		@for (user of users; track $index; let position = $index) { <div @fade>{{ user }}</div> }
		@for (user of users; track user.id) { <input [(ngModel)]="user.name"> }
		@for (item of [1, 2, 3]; track $index) { <input formControlName="x"> }
		@for (_item of items; track $index) { <input [(ngModel)]="x"> }
		@for (entry of entries; let at = $index; track at) { <textarea></textarea> }`
	got := indexTrackedLoops(template)
	want := []string{
		"item of items; track $index",
		"user of users; track $index; let position = $index",
		"entry of entries; let at = $index; track at",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestIndexTrackedLoopsIgnoresCommentsAndInterpolations(t *testing.T) {
	template := `<!-- @for (a of b; track $index) { <input [(ngModel)]="a"> } -->
		@for (item of items; track $index) { {{ '<input [(ngModel)]="x">' }} <b>{{ item }}</b> }
		@for (item of items; track $index) { <input type="text" value="[(ngModel)] <input [(ngModel)]=''>"> }`
	got := indexTrackedLoops(template)
	want := []string{"item of items; track $index"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestIndexTrackedLoopsNestedLoopsCountInnerTagsForBoth(t *testing.T) {
	template := `@for (a of as; track $index) { @for (b of bs; track b.id) { <input [formControl]="c"> } }
		@for (c of cs; track $index) { <p>text</p> }`
	got := indexTrackedLoops(template)
	want := []string{"a of as; track $index"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestIndexTrackedLoopsWithMultibyteText(t *testing.T) {
	template := "<p>héllo wörld ✓</p>\n@for (item of items; track $index) { <input [(ngModel)]=\"item\"> 日本語 }"
	got := indexTrackedLoops(template)
	want := []string{"item of items; track $index"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestBlockHeaderAtLookbehindAndKeywords(t *testing.T) {
	cases := []struct {
		text  string
		index int
		block string
		open  int
		ok    bool
	}{
		{"@for (x of y)", 0, "for", 5, true},
		{"@for(x of y)", 0, "for", 4, true},
		{"@else   if (a)", 0, "else   if", 11, true},
		{"@elseif (a)", 0, "", 0, false},
		{"a@if (a)", 1, "", 0, false},
		{" @if (a)", 1, "if", 5, true},
		{"x.@if (a)", 2, "", 0, false},
		{"@iffy (a)", 0, "", 0, false},
		{"@for", 0, "", 0, false},
	}
	for _, testCase := range cases {
		block, open, ok := blockHeaderAt(testCase.text, testCase.index)
		if block != testCase.block || open != testCase.open || ok != testCase.ok {
			t.Errorf("blockHeaderAt(%q, %d) = (%q, %d, %v), want (%q, %d, %v)", testCase.text, testCase.index, block, open, ok, testCase.block, testCase.open, testCase.ok)
		}
	}
}

func TestTagNameAt(t *testing.T) {
	tag, ok := tagNameAt("<INPUT type='x'>", 0)
	if !ok || tag.closing != "" || tag.name != "INPUT" || tag.end != 6 {
		t.Errorf("open tag: %+v %v", tag, ok)
	}
	tag, ok = tagNameAt("</div>", 0)
	if !ok || tag.closing != "/" || tag.name != "div" || tag.end != 5 {
		t.Errorf("closing tag: %+v %v", tag, ok)
	}
	for _, text := range []string{"<1a>", "</ div>", "< div>", "<!-- c -->", "<>"} {
		if _, found := tagNameAt(text, 0); found {
			t.Errorf("tagNameAt(%q) matched", text)
		}
	}
}

func TestAttributeAt(t *testing.T) {
	cases := []struct {
		text string
		name string
		end  int
		ok   bool
	}{
		{` [(ngModel)]="a b" x`, "[(ngModel)]", 18, true},
		{` a`, "a", 2, true},
		{` a = b c`, "a", 6, true},
		{` a="unterminated rest`, "a", 16, true},
		{` a=>`, "a", 2, true},
		{` a=  `, "a", 2, true},
		{` a='x' b`, "a", 6, true},
		{`a`, "", 0, false},
		{` /a`, "", 0, false},
		{` =a`, "", 0, false},
	}
	for _, testCase := range cases {
		name, end, ok := attributeAt(testCase.text, 0)
		if name != testCase.name || end != testCase.end || ok != testCase.ok {
			t.Errorf("attributeAt(%q) = (%q, %d, %v), want (%q, %d, %v)", testCase.text, name, end, ok, testCase.name, testCase.end, testCase.ok)
		}
	}
}

func TestStatefulAttributeNames(t *testing.T) {
	for _, name := range []string{"[(ngModel)]", "formControlName", "[formControl]", "[FORMCONTROLNAME]", "@fade", "[@fade]"} {
		if !statefulAttribute.Test(name) {
			t.Errorf("%q should be stateful", name)
		}
	}
	for _, name := range []string{"ngModel", "[ngModel]", "(click)", "@", "[@]", "class"} {
		if statefulAttribute.Test(name) {
			t.Errorf("%q should not be stateful", name)
		}
	}
}

func TestTracksIndex(t *testing.T) {
	cases := map[string]bool{
		"item of items; track $index":                        true,
		"item of items; track item.id":                       false,
		"item of items; let i = $index; track i":             true,
		"item of items; let a = $index, b = $index; track b": true,
		"item of items; let i = $count; track i":             false,
		"_item of items; track $index":                       false,
		"item of [1, 2]; track $index":                       false,
		"item of items":                                      false,
		"item items; track $index":                           false,
	}
	for header, want := range cases {
		if got := tracksIndex(header); got != want {
			t.Errorf("tracksIndex(%q) = %v, want %v", header, got, want)
		}
	}
}

func TestParenthesizedSkipsQuotedParentheses(t *testing.T) {
	cases := []struct{ text, want string }{
		{"a (b) c) tail", "a (b) c"},
		{`x === ')' && y) z`, `x === ')' && y`},
		{`x === "\")" ) z`, `x === "\")" `},
		{"never closes (", "never closes ("},
		{"héllo (é) ) end", "héllo (é) "},
	}
	for _, testCase := range cases {
		if got := parenthesized(testCase.text, 0); got != testCase.want {
			t.Errorf("parenthesized(%q) = %q, want %q", testCase.text, got, testCase.want)
		}
	}
}

func TestReferencePatternAndReadsMember(t *testing.T) {
	source := parse(t, "class A { total() { return 1; } get label() { return 2; } }")
	var method, getter *ast.Node
	for _, node := range tsx.Preorder(source) {
		if ast.IsMethodDeclaration(node) {
			method = node
		}
		if ast.IsGetAccessorDeclaration(node) {
			getter = node
		}
	}
	methodPattern := referencePattern("total", method)
	for expression, want := range map[string]bool{
		"total()":            true,
		"this.total()":       true,
		"this . total ()":    true,
		"other.total()":      false,
		"total":              false,
		"subtotal()":         false,
		"total2()":           false,
		"{ total: big }":     false,
		"x ? total() : 0":    true,
		"{ total: total() }": true,
	} {
		if got := readsMember(expression, methodPattern); got != want {
			t.Errorf("method read of %q = %v, want %v", expression, got, want)
		}
	}
	getterPattern := referencePattern("label", getter)
	for expression, want := range map[string]bool{
		"label":             true,
		"this.label":        true,
		"item.label":        false,
		"labels":            false,
		"{ label: active }": false,
		"a, label":          true,
		"x.y.this.label":    false,
	} {
		if got := readsMember(expression, getterPattern); got != want {
			t.Errorf("getter read of %q = %v, want %v", expression, got, want)
		}
	}
	dollar := referencePattern("$total", method)
	if !readsMember("$total()", dollar) || readsMember("x$total()", dollar) {
		t.Error("a member name with a dollar sign must be matched literally")
	}
}

func TestNameParts(t *testing.T) {
	cases := []struct {
		text string
		want []string
	}{
		{"userId", []string{"user", "id"}},
		{"cache[req.params.slug]", []string{"cache", "req", "params", "slug", ""}},
		{"HTTPRequest", []string{"httprequest"}},
		{"locale2Code", []string{"locale2", "code"}},
		{"", []string{""}},
	}
	for _, testCase := range cases {
		if got := nameParts(testCase.text); !slices.Equal(got, testCase.want) {
			t.Errorf("nameParts(%q) = %q, want %q", testCase.text, got, testCase.want)
		}
	}
}

func TestIsComparisonToken(t *testing.T) {
	if !isComparisonToken(ast.KindLessThanToken) || !isComparisonToken(ast.KindExclamationEqualsEqualsToken) {
		t.Error("comparison operators must count")
	}
	if isComparisonToken(ast.KindPlusToken) || isComparisonToken(ast.KindAmpersandAmpersandToken) || isComparisonToken(ast.KindEqualsToken) {
		t.Error("other operators must not count")
	}
}

func TestIsEmptyCollectionAndLiteralKey(t *testing.T) {
	source := parse(t, "const a = {}; const b = []; const c = new Map(); const d = new Set([1]); const e = new Map([[1, 2]], 3); const f = (new Set()); const g = 5;")
	var shapes []collectionShape
	for _, statement := range source.Statements.Nodes {
		declaration := statement.AsVariableStatement().DeclarationList.AsVariableDeclarationList().Declarations.Nodes[0]
		shapes = append(shapes, isEmptyCollection(declaration.Initializer()))
	}
	want := []collectionShape{shapeObject, shapeArray, shapeMap, shapeSet, "", shapeSet, ""}
	if !slices.Equal(shapes, want) {
		t.Fatalf("shapes = %q, want %q", shapes, want)
	}
	if !isLiteralKey(nil) {
		t.Error("a missing key counts as a literal key")
	}
}

func parse(t *testing.T, source string) *ast.SourceFile {
	t.Helper()
	return parser.ParseSourceFile(ast.SourceFileParseOptions{FileName: "/project/test.ts", Path: "/project/test.ts"}, source, core.ScriptKindTS)
}
