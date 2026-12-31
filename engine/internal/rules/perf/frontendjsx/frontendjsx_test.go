package frontendjsx

import (
	"testing"

	"github.com/loadwise-dev/loadwise/engine/internal/jskit"
	"github.com/loadwise-dev/loadwise/engine/internal/testprogram"
	"github.com/loadwise-dev/loadwise/engine/internal/tsgo/ast"
)

func TestUnthrottledInputFetchStaysInsideHandler(t *testing.T) {
	for handler, want := range map[string]bool{
		"() => fetch(url)":                                     true,
		"() => (fetch as any)(url)":                            true,
		"() => setTimeout(() => fetch(url), 50)":               false,
		"() => { fetch(url); later(() => Date.now()); }":       true,
		"() => { fetch(url); Date.now(); }":                    false,
		"event => { if (event.timeStamp > last) fetch(url); }": false,
		"() => { performance.now(); fetch(url); }":             false,
		"fetch => fetch(url)":                                  false,
		"() => api.fetch(url)":                                 false,
	} {
		project := testprogram.New(t, map[string]string{"input.ts": "export const onChange = " + handler + ";"})
		callback := testprogram.Find(project.File(t, "input.ts"), ast.IsArrowFunction)
		got := callsUnthrottledFetch(callback, project.Checker)
		if got != want {
			t.Errorf("%s: unthrottled fetch = %v, want %v", handler, got, want)
		}
	}
}

func TestIsSafeInteger(t *testing.T) {
	cases := map[string]bool{
		"3":                true,
		"0":                true,
		"1000":             true,
		"9007199254740991": true,
		"9007199254740992": false,
		"1.5":              false,
		"abc":              false,
		"":                 true,
	}
	for text, want := range cases {
		if got := isSafeInteger(text); got != want {
			t.Errorf("isSafeInteger(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestLoopAliases(t *testing.T) {
	text := func(value string) *string { return &value }
	numeric := jskit.NewSet("count")
	scope := jskit.NewSet("count")
	cases := []struct {
		name         string
		loop         *string
		ancestors    []*jskit.Set[string]
		hasAncestors bool
		want         *loopAliases
	}{
		{"index over array", text("(row, index) in rows"), nil, false, &loopAliases{"row", "index"}},
		{"of keyword", text("(row, i) of rows"), nil, false, &loopAliases{"row", "i"}},
		{"unsuffixed second alias is a key", text("(value, key) in object"), nil, false, nil},
		{"third alias is the index", text("(value, key, position) in object"), nil, false, &loopAliases{"value", "position"}},
		{"unused item", text("(_row, index) in rows"), nil, false, nil},
		{"fixed list", text("(row, index) in [1, 2, 3]"), nil, false, nil},
		{"range of positions", text("(row, index) in 5"), nil, false, nil},
		{"object literal source", text("(row, index) in { a: 1 }"), nil, false, nil},
		{"numeric constant", text("(row, index) in count"), nil, true, nil},
		{"numeric constant shadowed", text("(row, index) in count"), []*jskit.Set[string]{scope}, true, &loopAliases{"row", "index"}},
		{"numeric constant without scopes", text("(row, index) in count"), nil, false, &loopAliases{"row", "index"}},
		{"no parentheses", text("row in rows"), nil, false, nil},
		{"unbalanced", text("(row, [index) in rows"), nil, false, nil},
		{"absent", nil, nil, false, nil},
	}
	for _, test := range cases {
		got := loopAliasesOf(test.loop, numeric, test.ancestors, test.hasAncestors)
		switch {
		case got == nil && test.want == nil:
		case got == nil || test.want == nil || *got != *test.want:
			t.Errorf("%s: got %v, want %v", test.name, got, test.want)
		}
	}
}

func TestBindsPositionState(t *testing.T) {
	text := func(value string) *string { return &value }
	aliases := loopAliases{item: "row", index: "index"}
	cases := []struct {
		value *string
		want  bool
	}{
		{text("open[index]"), true},
		{text("open [ index ]"), true},
		{text("row.open[index]"), false},
		{text("row[index]"), false},
		{text("open[other]"), false},
		{text("open"), false},
		{nil, false},
	}
	for _, test := range cases {
		got := bindsPositionState(test.value, aliases)
		if got != test.want {
			shown := "<nil>"
			if test.value != nil {
				shown = *test.value
			}
			t.Errorf("bindsPositionState(%s) = %v, want %v", shown, got, test.want)
		}
	}
}

func TestIsObjectLiteralSource(t *testing.T) {
	cases := map[string]bool{
		"{ a: 1 }":   true,
		"({ a: 1 })": true,
		"rows":       false,
		"{ a: ":      false,
		"(rows)":     false,
	}
	for source, want := range cases {
		if got := isObjectLiteralSource(source); got != want {
			t.Errorf("isObjectLiteralSource(%q) = %v, want %v", source, got, want)
		}
	}
}

func TestReadVueNumericConstants(t *testing.T) {
	source := "<template><li v-for=\"(n, index) in count\" :key=\"index\"></li></template>\n" +
		"<script setup lang=\"ts\">\nconst count = 3;\nconst name = 'x';\nlet mutable = 4;\nconst big = 9007199254740993;\n</script>\n"
	numeric := ReadVueNumericConstants("App.vue", source)
	if !numeric.Has("count") || numeric.Has("name") || numeric.Has("mutable") || numeric.Has("big") {
		t.Errorf("numeric constants = %v", numeric.Values())
	}
	twoScripts := source + "<script setup>\nconst other = 1;\n</script>\n"
	if ReadVueNumericConstants("App.vue", twoScripts).Len() != 0 {
		t.Errorf("two setup scripts must give no constants")
	}
	external := "<template><li v-for=\"(n, index) in count\"></li></template>\n<script setup src=\"./x.ts\"></script>\n"
	if ReadVueNumericConstants("App.vue", external).Len() != 0 {
		t.Errorf("an external setup script must give no constants")
	}
	if ReadVueNumericConstants("App.vue", "<script setup>const count = 3</script>").Len() != 0 {
		t.Errorf("a file without v-for must give no constants")
	}
}

func TestUrlPatterns(t *testing.T) {
	absolute := map[string]bool{
		"https://api.example.com/items": true,
		"HTTP://example.com":            true,
		"/api/items":                    false,
		"//cdn.example.com":             false,
	}
	for text, want := range absolute {
		if got := absoluteUrl.Test(text); got != want {
			t.Errorf("absoluteUrl(%q) = %v, want %v", text, got, want)
		}
	}
	rootRelative := map[string]bool{"/api/items": true, "//cdn.example.com": false, "api": false, "/": true}
	for text, want := range rootRelative {
		if got := rootRelativeUrl.Test(text); got != want {
			t.Errorf("rootRelativeUrl(%q) = %v, want %v", text, got, want)
		}
	}
}

func TestRouteFilePatterns(t *testing.T) {
	cases := []struct {
		pattern string
		path    string
		want    bool
	}{
		{"app", "app/page.tsx", true},
		{"app", "src/app/blog/[slug]/layout.JS", true},
		{"app", "app/blog/route.ts", false},
		{"app", "components/app/page.tsx", false},
		{"pages", "pages/index.tsx", true},
		{"pages", "src/pages/api/user.ts", false},
		{"pages", "pages/api", false},
		{"route", "apps/web/app/page.tsx", true},
		{"route", "apps/web/pages/a/b.mjs", true},
		{"route", "lib/util.ts", false},
	}
	for _, test := range cases {
		var got bool
		switch test.pattern {
		case "app":
			got = appRouterFile.Test(test.path)
		case "pages":
			got = pagesRouterFile.Test(test.path)
		default:
			got = routeFileName.Test(test.path)
		}
		if got != test.want {
			t.Errorf("%s pattern on %q = %v, want %v", test.pattern, test.path, got, test.want)
		}
	}
}
